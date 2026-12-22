//go:build linux || darwin

package pool

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pooltest"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/spawnpolicy"
	"github.com/stretchr/testify/require"
)

const (
	localSidecar = "local-sidecar:test"
	validConfig  = `{"image":"local-base:test"}`
	testAgent    = "test"
)

type fakeBuildDocker struct{ builds [][]string }

func (f *fakeBuildDocker) Output(_ context.Context, args ...string) ([]byte, error) {
	id := "sha256:" + strings.Repeat("1", 64)
	if args[2] == "--format" {
		return []byte(id + "\n"), nil
	}
	return []byte(`[{"Id":"` + id + `","Config":{"Env":["PATH=/usr/bin"]}}]`), nil
}

func (f *fakeBuildDocker) Stream(_ context.Context, args ...string) error {
	f.builds = append(f.builds, args)
	return nil
}

func prepareLocal(t *testing.T, dir, pin string) (prepareRun, *fakeBuildDocker, error) {
	t.Helper()
	pool, err := poolconfig.Load(writePinnedPool(t, pin))
	require.NoError(t, err)
	docker := &fakeBuildDocker{}
	opts := localRunOptions{checkout: dir, sidecar: localSidecar, docker: docker}
	prepare, err := opts.preparer(t.Context(), prepareRequest{
		pool: pool, root: t.TempDir(), log: io.Discard,
	})
	return prepare, docker, err
}

func TestPreparationBuildsThePinnedCommit(t *testing.T) {
	dir, pin := pooltest.Checkout(t, validConfig)
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, pooltest.ConfigPath), []byte(`{"privileged":true}`), 0o600,
	))
	prepare, docker, err := prepareLocal(t, dir, pin)
	require.NoError(t, err)
	require.Len(t, docker.builds, 1)
	built, err := prepare(t.Context(), pin)
	require.NoError(t, err)
	spec, ok := built.Spec()
	require.True(t, ok)
	require.True(t, spec.LocalImagesOnly)
	require.Equal(t, spec.Image, spec.Egress.Image)
	require.NotEmpty(t, built.ExecPrefix())

	built, err = prepare(t.Context(), strings.Repeat("a", 40))
	require.Zero(t, built)
	require.EqualError(t, err, (&spawnpolicy.Refusal{
		Reason: spawnpolicy.ReasonConfig, Field: "ref",
	}).Error())
}

func TestPreparationRefusesBeforeAnyBuild(t *testing.T) {
	for _, tc := range []struct{ name, config, want string }{
		{"privileged", `{"image":"local-base:test","privileged":true}`, "privileged"},
		{"docker in docker", `{"image":"i","features":{"ghcr.io/x/docker-in-docker:2":{}}}`, "features"},
		{"host command", `{"image":"i","initializeCommand":"true"}`, "initializeCommand"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, pin := pooltest.Checkout(t, tc.config)
			_, docker, err := prepareLocal(t, dir, pin)
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, docker.builds)
		})
	}
}

func TestPreparationRefusesUnknownRefAndCredentials(t *testing.T) {
	dir, _ := pooltest.Checkout(t, validConfig)
	_, _, err := prepareLocal(t, dir, strings.Repeat("0", 40))
	require.ErrorContains(t, err, "spec.source.ref")

	pool, err := poolconfig.Load(writeUpConfig(t))
	require.NoError(t, err)
	pool.Spec.Credentials = []poolconfig.Credential{{Name: "github"}}
	var log bytes.Buffer
	_, err = localRunOptions{}.preparer(t.Context(), prepareRequest{
		pool: pool, root: t.TempDir(), log: &log,
	})
	require.ErrorContains(t, err, "credentials are not supported")
}

func writePinnedPool(t *testing.T, pin string) string {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	const file = "pool.yaml"
	data := fmt.Sprintf(`apiVersion: devsy.sh/v1alpha1
kind: Pool
metadata: {name: agents}
spec:
  source: {repo: "https://example.test/repo", ref: "%s"}
  provider: {name: docker}
  agents:
    test: {command: ["echo"]}
`, pin)
	require.NoError(t, root.WriteFile(file, []byte(data), 0o600))
	return filepath.Join(dir, file)
}

func shortPoolTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pool-run-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	return dir
}
