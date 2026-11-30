package specbuild

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/pool/spawnpolicy"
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

func TestPrepareDoesNotLoseInheritedPolicySettings(t *testing.T) {
	for _, tc := range []struct{ key, value, empty string }{
		{"privileged", "true", ""},
		{"runArgs", `["--network=host"]`, "[]"},
		{"capAdd", `["SYS_ADMIN"]`, "[]"},
		{"securityOpt", `["seccomp=unconfined"]`, "[]"},
		{"mounts", `["type=bind,source=/var/run/docker.sock,target=/sock"]`, "[]"},
		{"features", `{"ghcr.io/devcontainers/features/docker-in-docker:2":{}}`, "{}"},
		{"build", `{"context":"/outside"}`, "{}"},
		{"context", `"/outside"`, `""`},
		{"dockerFile", `"/outside/Dockerfile"`, `""`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			req, images := request(t), &fakeImages{}
			put(t, req, "parent.json", `{"`+tc.key+`":`+tc.value+`}`)
			for _, value := range []string{"null", tc.empty} {
				if value == "" {
					continue
				}
				put(
					t,
					req,
					req.DevcontainerPath,
					`{"extends":"parent.json","`+tc.key+`":`+value+`}`,
				)
				built, err := Prepare(t.Context(), req, images)
				require.Zero(t, built, "%s: %s", tc.key, value)
				var refusal *spawnpolicy.Refusal
				require.ErrorAs(t, err, &refusal, "%s: %s", tc.key, value)
			}
			require.Empty(t, images.calls)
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
	link := filepath.Join(req.SourceDir, ".devcontainer/a.json")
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
