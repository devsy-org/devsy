package specbuild

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/stretchr/testify/require"
)

func nested(t *testing.T, doc string) (Request, *fakeImages) {
	t.Helper()
	req := request(t)
	req.DevcontainerPath = ""
	writeDocument(t, req.SourceDir, defaultConfigPath, doc)
	return req, &fakeImages{}
}

func TestPrepareAcceptsCommonDevcontainerSettings(t *testing.T) {
	for _, tc := range []struct{ name, doc string }{
		{"build above the config folder", `{"build":{"dockerfile":"../Dockerfile","context":".."}}`},
		{"legacy build", `{"dockerFile":"Dockerfile","context":".."}`},
		{"volume and tmpfs mounts", `{"image":"i","mounts":[
			"source=cache-${devcontainerId},target=/cache,type=volume","type=tmpfs,target=/scratch"]}`},
		{"harmless run args", `{"image":"i","runArgs":["--init","--memory","1g","--hostname=a"]}`},
		{"workspace mount", `{"image":"i","workspaceFolder":"/workspace",
			"workspaceMount":"source=${localWorkspaceFolder},target=/workspace,type=bind"}`},
		{"features", `{"image":"i","features":{"ghcr.io/devcontainers/features/node:1":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, images := nested(t, tc.doc)
			_, err := Prepare(t.Context(), req, images)
			require.NoError(t, err)
			require.Len(t, images.calls, 1)
		})
	}
}

func TestPrepareRefusesWhatWouldReachTheHost(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      spawnpolicy.Refusal
	}{
		{
			"context above the checkout", `{"build":{"dockerfile":"Dockerfile","context":"../.."}}`,
			refusal(spawnpolicy.ReasonBuild, "build.context"),
		},
		{
			"bind mount", `{"image":"i","mounts":["source=data,target=/w,type=bind"]}`,
			refusal(spawnpolicy.ReasonConfig, fieldMounts),
		},
		{
			"unsafe mount target", `{"image":"i","mounts":["type=volume,source=a,target=/a b"]}`,
			refusal(spawnpolicy.ReasonConfig, fieldMounts),
		},
		{
			"cap add run arg", `{"image":"i","runArgs":["--cap-add=SYS_ADMIN"]}`,
			refusal(spawnpolicy.ReasonCapAdd, "runArgs[0]"),
		},
		{
			"feature outside the checkout", `{"image":"i","features":{"../../tool":{}}}`,
			refusal(spawnpolicy.ReasonConfig, "features"),
		},
		{
			"read only root", `{"image":"i","runArgs":["--read-only"]}`,
			refusal(spawnpolicy.ReasonConfig, "runArgs"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, images := nested(t, tc.doc)
			built, err := Prepare(t.Context(), req, images)
			checkRefusal(t, built, err, tc.want)
			require.Empty(t, images.calls)
		})
	}
}

func TestPrepareRefusesBuildPathLinkedOutOfTheCheckout(t *testing.T) {
	req, images := nested(t, `{"build":{"dockerfile":"Dockerfile"}}`)
	outside := filepath.Join(t.TempDir(), "Dockerfile")
	require.NoError(t, os.WriteFile(outside, []byte("FROM scratch\n"), 0o600))
	require.NoError(t, os.Symlink(outside,
		filepath.Join(req.SourceDir, ".devcontainer", "Dockerfile")))
	built, err := Prepare(t.Context(), req, images)
	checkRefusal(t, built, err, refusal(spawnpolicy.ReasonBuild, "build.dockerfile"))
}

func TestPrepareFindsRootDevcontainerFile(t *testing.T) {
	req, images := request(t), &fakeImages{}
	req.DevcontainerPath = ""
	put(t, req, rootConfigPath, `{"image":"root:test"}`)
	_, err := Prepare(t.Context(), req, images)
	require.NoError(t, err)
	require.Equal(t, "root:test", images.calls[0].Image)
}
