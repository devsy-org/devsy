package specbuild

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestPrepareRefusesDeepDocuments(t *testing.T) {
	for _, tc := range []struct{ name, contents string }{
		{"array", strings.Repeat("[", 1<<20)},
		{"object", deepObjects(1 << 20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, images := request(t), &fakeImages{}
			put(t, req, req.DevcontainerPath, tc.contents)
			built, err := Prepare(t.Context(), req, images)
			checkRefusal(t, built, err, spawnpolicy.Refusal{
				Reason: spawnpolicy.ReasonConfigDepth, Field: fieldDevcontainerPath,
			})
			require.Empty(t, images.calls)
		})
	}
}

type inheritedPolicyCase struct {
	key, value, empty string
	null, cleared     spawnpolicy.Refusal
}

func refusal(reason spawnpolicy.Reason, field string) spawnpolicy.Refusal {
	return spawnpolicy.Refusal{Reason: reason, Field: field}
}

func inheritedPolicyCases() []inheritedPolicyCase {
	const dind = "features[0]"
	unsupported := func(field string) spawnpolicy.Refusal {
		return refusal(spawnpolicy.ReasonConfig, field)
	}
	return append([]inheritedPolicyCase{
		{
			"privileged",
			"true",
			"",
			refusal(spawnpolicy.ReasonPrivileged, "privileged"),
			refusal("", ""),
		},
		{
			"runArgs", `["--network=host"]`, "[]",
			refusal(spawnpolicy.ReasonNetwork, "runArgs[0]"), unsupported("runArgs"),
		},
		{
			"capAdd", `["SYS_ADMIN"]`, "[]",
			refusal(spawnpolicy.ReasonCapAdd, "capAdd[0]"), unsupported("capAdd"),
		},
		{
			"securityOpt", `["seccomp=unconfined"]`, "[]",
			refusal(spawnpolicy.ReasonSecurityOpt, "securityOpt[0]"), unsupported("securityOpt"),
		},
		{
			"mounts", `["type=bind,source=/var/run/docker.sock,target=/sock"]`, "[]",
			refusal(spawnpolicy.ReasonDockerSocket, "mounts[0]"), unsupported(fieldMounts),
		},
		{
			"features",
			`{"ghcr.io/devcontainers/features/docker-in-docker:2":{}}`,
			"{}",
			refusal(
				spawnpolicy.ReasonDockerInDocker,
				dind,
			),
			refusal(spawnpolicy.ReasonDockerInDocker, dind),
		},
	}, buildPolicyCases()...)
}

func buildPolicyCases() []inheritedPolicyCase {
	return []inheritedPolicyCase{
		{
			"build",
			`{"context":"/outside"}`,
			"",
			refusal(
				spawnpolicy.ReasonBuild,
				"build.context",
			),
			spawnpolicy.Refusal{},
		},
		{
			"context",
			`"/outside"`,
			`""`,
			refusal(
				spawnpolicy.ReasonBuild,
				"context",
			),
			refusal(spawnpolicy.ReasonBuild, "context"),
		},
		{
			"dockerFile",
			`"/outside/Dockerfile"`,
			`""`,
			refusal(
				spawnpolicy.ReasonBuild,
				"dockerFile",
			),
			refusal(spawnpolicy.ReasonBuild, "dockerFile"),
		},
	}
}

func TestPrepareDoesNotLoseInheritedPolicySettings(t *testing.T) {
	for _, tc := range inheritedPolicyCases() {
		t.Run(tc.key, func(t *testing.T) {
			req, images := request(t), &fakeImages{}
			put(t, req, "parent.json", `{"image":"base:test","`+tc.key+`":`+tc.value+`}`)
			for _, c := range []struct {
				value string
				want  spawnpolicy.Refusal
			}{{"null", tc.null}, {tc.empty, tc.cleared}} {
				if c.value == "" {
					continue
				}
				doc := `{"extends":"parent.json","` + tc.key + `":` + c.value + `}`
				put(t, req, req.DevcontainerPath, doc)
				built, err := Prepare(t.Context(), req, images)
				require.Zero(t, built, "%s: %s", tc.key, c.value)
				var got *spawnpolicy.Refusal
				require.ErrorAs(t, err, &got, "%s: %s", tc.key, c.value)
				require.Equal(t, c.want, *got, "%s: %s", tc.key, c.value)
			}
			require.Empty(t, images.calls)
		})
	}
}

func TestPreparePassesEnvironmentToTheResolver(t *testing.T) {
	const parent = `{"image":"base:test","containerEnv":{"APP_MODE":"required"}}`
	for _, tc := range []struct {
		name, doc, container string
		remote               bool
	}{
		{fieldContainerEnv, parent, "required", false},
		{"remoteEnv", `{"image":"base:test","remoteEnv":{"APP_MODE":"required"}}`, "", true},
		{"inherited containerEnv", `{"extends":"parent.json"}`, "required", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, images := request(t), &fakeImages{}
			put(t, req, "parent.json", parent)
			put(t, req, req.DevcontainerPath, tc.doc)
			_, err := Prepare(t.Context(), req, images)
			require.NoError(t, err)
			require.Len(t, images.calls, 1)
			got := images.calls[0].Config
			require.Equal(t, tc.container, got.ContainerEnv["APP_MODE"])
			require.Equal(t, tc.remote, got.RemoteEnv["APP_MODE"] != nil)
		})
	}
}

func TestSymlinkedRootUsesLogicalDeclaringDirectory(t *testing.T) {
	req, images := request(t), &fakeImages{}
	writeDocument(t, req.SourceDir, "nested/child.json", `{"extends":"base.json"}`)
	put(t, req, "base.json", `{"image":"logical"}`)
	put(t, req, "nested/base.json", `{"image":"physical"}`)
	link := filepath.Join(req.SourceDir, req.DevcontainerPath)
	require.NoError(t, os.Symlink(filepath.Join("nested", "child.json"), link))
	shared, err := config.ParseDevContainerJSONFile(t.Context(), link)
	require.NoError(t, err)
	require.Equal(t, "logical", shared.Image)
	_, err = Prepare(t.Context(), req, images)
	require.NoError(t, err)
	require.Len(t, images.calls, 1)
	require.Equal(t, shared.Image, images.calls[0].Image)
}

func TestSymlinkedParentUsesLogicalDeclaringDirectory(t *testing.T) {
	req, images := request(t), &fakeImages{}
	req.DevcontainerPath = ".devcontainer/devcontainer.json"
	writeDocument(t, req.SourceDir, req.DevcontainerPath, `{"extends":"a.json"}`)
	writeDocument(t, req.SourceDir, ".devcontainer/b.json", `{"privileged":true}`)
	writeDocument(t, req.SourceDir, "x/a.json", `{"extends":"b.json"}`)
	writeDocument(t, req.SourceDir, "x/b.json", `{}`)
	link := filepath.Join(req.SourceDir, ".devcontainer", "a.json")
	require.NoError(t, os.Symlink(filepath.Join("..", "x", "a.json"), link))
	built, err := Prepare(t.Context(), req, images)
	checkRefusal(
		t,
		built,
		err,
		spawnpolicy.Refusal{Reason: spawnpolicy.ReasonPrivileged, Field: "privileged"},
	)
	require.Empty(t, images.calls)
}

func TestBuiltHasNoExportedFields(t *testing.T) {
	for field := range reflect.TypeFor[Built]().Fields() {
		require.False(t, field.IsExported(), field.Name)
	}
}
