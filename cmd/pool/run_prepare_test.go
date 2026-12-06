//go:build linux || darwin

package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"github.com/devsy-org/devsy/internal/pooltest"
	"github.com/devsy-org/devsy/pkg/pool/daemon"
	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/devsy-org/devsy/pkg/pool/spawnpolicy"
	"github.com/stretchr/testify/require"
)

const (
	localBase    = "local-base:test"
	localSidecar = "local-sidecar:test"
	validConfig  = `{"image":"local-base:test"}`
	testAgent    = "test"
)

type localTestQuery struct {
	daemonQuery
	missing, label string
	beforeInspect  func(string)
}

func (q *localTestQuery) Run(ctx context.Context, args ...string) ([]byte, error) {
	if args[0] != "image" {
		return q.daemonQuery.Run(ctx, args...)
	}
	if len(args) != 6 || args[1] != "inspect" || args[4] != "--" || args[5] == q.missing {
		return nil, errors.New("image not available")
	}
	if q.beforeInspect != nil {
		q.beforeInspect(args[5])
	}
	return renderLocalTestImage(args[3], q.label)
}

func renderLocalTestImage(format, label string) ([]byte, error) {
	cfg := map[string]any{}
	if label != "" {
		cfg["Labels"] = json.RawMessage("{" + label + "}")
	}
	image := map[string]any{"Id": "sha256:" + strings.Repeat("1", 64), "Config": cfg}
	toJSON := func(v any) (string, error) {
		raw, err := json.Marshal(v)
		return string(raw), err
	}
	tmpl, err := template.New("inspect").Option("missingkey=error").
		Funcs(template.FuncMap{"json": toJSON}).Parse(format)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = tmpl.Execute(&out, image)
	return out.Bytes(), err
}

func TestPoolOptInRefusalLeavesNoAdmissionOrResources(t *testing.T) {
	dir, pin := pooltest.Checkout(t, `{"image":"local-base:test","privileged":true}`)
	requirePoolRunRefused(t, dir, pin)
}

func TestMissingPinnedInputsLeaveNoAdmissionOrResources(t *testing.T) {
	t.Run("commit", func(t *testing.T) {
		dir, _ := pooltest.Checkout(t, validConfig)
		requirePoolRunRefused(t, dir, strings.Repeat("0", 40))
	})
	t.Run("config", func(t *testing.T) {
		dir, pin := pooltest.CheckoutTree(t, map[string]string{"other.json": validConfig}, nil)
		requirePoolRunRefused(t, dir, pin)
	})
}

func requirePoolRunRefused(t *testing.T, dir, pin string) {
	t.Helper()
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DEVSY_HOME", shortPoolTemp(t))
	file := writePinnedPool(t, pin)
	query := &localTestQuery{}
	query.endpoint, query.info = unixEndpoint, nativeInfo
	backend := &refusalBackend{}
	run := func(ctx context.Context, cfg daemon.Config) error {
		cfg.NewBackend = func(*session.Lock, *channel.Hub) daemon.Backend { return backend }
		return daemon.Run(ctx, cfg)
	}
	opts := upOptions{
		goos: testLinux, file: file, query: query, run: run,
		local: localRunOptions{dir, localSidecar},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := launchPool(ctx, t, cancel, opts)
	root, err := poolRoot()
	require.NoError(t, err)
	layout, err := session.NewLayout(root, "agents")
	require.NoError(t, err)
	readUpSocket(t, connectUpSocket(t, layout.SocketPath()), `{"v":1,"op":"ping"}`)
	calls, audit := backend.Calls(), poolAuditBytes(t, layout.AuditDir())
	err = runOptions{file: file, agent: testAgent, key: "refused"}.run(
		ctx, "agents", runOutput{io.Discard, io.Discard},
	)
	require.EqualError(
		t,
		err,
		"pool run: invalid_request: workspace configuration refused by spawn policy",
	)
	list := readUpSocket(t, connectUpSocket(t, layout.SocketPath()), `{"v":1,"op":"list"}`)
	require.Equal(t, []any{}, list["sessions"])
	require.Empty(t, backend.Snapshot())
	require.Equal(t, calls, backend.Calls())
	require.Equal(t, audit, poolAuditBytes(t, layout.AuditDir()))
	cancel()
	require.NoError(t, <-result)
}

func TestLocalPreparationReadsCommittedConfigAndParents(t *testing.T) {
	const parentPath = ".devcontainer/parent.json"
	const missing = "edited:test"
	dir, pin := pooltest.CheckoutTree(t, map[string]string{
		pooltest.ConfigPath: `{"extends":"parent.json"}`,
		parentPath:          validConfig,
	}, nil)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	query := &localTestQuery{missing: missing}
	query.beforeInspect = func(image string) {
		if image != localSidecar {
			return
		}
		require.NoError(
			t,
			root.WriteFile(pooltest.ConfigPath, []byte(`{"privileged":true}`), 0o600),
		)
		require.NoError(t, root.WriteFile(parentPath, []byte(`{"image":"`+missing+`"}`), 0o600))
	}
	pool, err := poolconfig.Load(writePinnedPool(t, pin))
	require.NoError(t, err)
	prepare, err := (localRunOptions{dir, localSidecar}).preparer(pool, query)
	require.NoError(t, err)
	built, err := prepare(t.Context(), pin)
	require.NoError(t, err)
	spec, ok := built.Spec()
	require.True(t, ok)
	require.True(t, spec.LocalImagesOnly)
}

func TestLocalPreparationIgnoresIndexFlagsOnEditedConfig(t *testing.T) {
	const missing = "edited:test"
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			dir, pin := pooltest.Checkout(t, validConfig)
			//nolint:gosec // flag comes from the fixed list above
			git := exec.CommandContext(
				t.Context(),
				"git",
				"update-index",
				flag,
				pooltest.ConfigPath,
			)
			setCheckoutEnv(dir, git)
			out, err := git.CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.NoError(t, os.WriteFile(
				filepath.Join(dir, pooltest.ConfigPath), []byte(`{"image":"`+missing+`"}`), 0o600,
			))
			pool, err := poolconfig.Load(writePinnedPool(t, pin))
			require.NoError(t, err)
			prepare, err := (localRunOptions{dir, localSidecar}).preparer(
				pool, &localTestQuery{missing: missing},
			)
			require.NoError(t, err)
			built, err := prepare(t.Context(), pin)
			require.NoError(t, err)
			spec, ok := built.Spec()
			require.True(t, ok)
			require.True(t, spec.LocalImagesOnly)
		})
	}
}

func TestLocalPreparationConstrainsCommittedPaths(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		allowed      bool
	}{
		{"in-tree link", "../shared.json", true},
		{"escaping link", "../../outside.json", false},
		{"absolute link", "/outside.json", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, pin := pooltest.CheckoutTree(t, map[string]string{
				pooltest.ConfigPath: `{"extends":"link.json"}`,
				"shared.json":       validConfig,
			}, map[string]string{".devcontainer/link.json": tc.target})
			pool, err := poolconfig.Load(writePinnedPool(t, pin))
			require.NoError(t, err)
			prepare, err := (localRunOptions{dir, localSidecar}).preparer(pool, &localTestQuery{})
			require.NoError(t, err)
			built, err := prepare(t.Context(), pin)
			if tc.allowed {
				require.NoError(t, err)
				_, ok := built.Spec()
				require.True(t, ok)
				return
			}
			require.ErrorContains(t, err, "in extends")
		})
	}
}

func TestLocalPreparationRefusesUnpinnedInputs(t *testing.T) {
	for _, tc := range []struct{ name, ref, missing, label, want string }{
		{name: "different ref", ref: strings.Repeat("a", 40), want: "ref"},
		{name: "absent sidecar", missing: localSidecar, want: "sidecar image"},
		{name: "absent workspace", missing: localBase, want: "image"},
		{name: "image metadata", label: `"devcontainer.metadata":""`, want: "image.metadata"},
		{name: "dirty checkout", want: "clean checkout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, pin := pooltest.Checkout(t, validConfig)
			if tc.name == "dirty checkout" {
				require.NoError(
					t,
					os.WriteFile(filepath.Join(dir, pooltest.ConfigPath), []byte("{}"), 0o600),
				)
			}
			pool, err := poolconfig.Load(writePinnedPool(t, pin))
			require.NoError(t, err)
			prepare, err := (localRunOptions{dir, localSidecar}).preparer(
				pool, &localTestQuery{missing: tc.missing, label: tc.label},
			)
			require.NoError(t, err)
			built, err := prepare(t.Context(), tc.ref)
			_, ok := built.Spec()
			require.False(t, ok)
			refusal, ok := errors.AsType[*spawnpolicy.Refusal](err)
			require.True(t, ok, "%v", err)
			require.Equal(t, tc.want, refusal.Field)
		})
	}
}

func TestLocalPreparationKeepsPoolPolicyAndLimits(t *testing.T) {
	dir, pin := pooltest.Checkout(t, validConfig)
	pool, err := poolconfig.Load(writePinnedPool(t, pin))
	require.NoError(t, err)
	pool.Spec.Workspace.Limits.Pids = new(int64(64))
	prepare, err := (localRunOptions{dir, localSidecar}).preparer(pool, &localTestQuery{})
	require.NoError(t, err)
	built, err := prepare(t.Context(), pin)
	require.NoError(t, err)
	spec, ok := built.Spec()
	require.True(t, ok)
	require.True(t, spec.LocalImagesOnly)
	require.EqualValues(t, 64, spec.Limits.Pids)
	require.Equal(t, pool.Spec.Egress, spec.Egress.Config.Egress)
	require.Equal(t, spec.Image, spec.Egress.Image)
}

func TestLocalPreparationRequiresBothFlagsAndCommit(t *testing.T) {
	pool, err := poolconfig.Load(writeUpConfig(t))
	require.NoError(t, err)
	prepare, err := (localRunOptions{}).preparer(pool, nil)
	require.NoError(t, err)
	require.Nil(t, prepare)
	for _, opts := range []localRunOptions{{checkout: "/tmp"}, {sidecar: localSidecar}} {
		prepare, err := opts.preparer(pool, nil)
		require.ErrorContains(t, err, "together")
		require.Nil(t, prepare)
	}
	prepare, err = (localRunOptions{"/tmp", localSidecar}).preparer(pool, nil)
	require.ErrorContains(t, err, "full spec.source.ref")
	require.Nil(t, prepare)
}

func shortPoolTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pool-run-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	return dir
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
