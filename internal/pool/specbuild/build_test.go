package specbuild

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/stretchr/testify/require"
)

type fakeImages struct {
	label string
	calls []ImageRequest
}

func (f *fakeImages) Resolve(_ context.Context, req ImageRequest) (ImageInfo, error) {
	f.calls = append(f.calls, req)
	return ImageInfo{ID: "sha256:" + strings.Repeat("a", 64), Metadata: []byte(f.label)}, nil
}

func request(t *testing.T) Request {
	t.Helper()
	dir := t.TempDir()
	return Request{
		WorkspaceRoot: dir, SourceDir: dir, Home: t.TempDir(), Ref: "feature",
		DevcontainerPath: "devcontainer.json",
	}
}

func put(t *testing.T, req Request, file, data string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(req.SourceDir, file), []byte(data), 0o600))
}

func checkRefusal(t *testing.T, built Built, err error, want spawnpolicy.Refusal) {
	t.Helper()
	require.Zero(t, built)
	var ref *spawnpolicy.Refusal
	require.ErrorAs(t, err, &ref)
	require.Equal(t, want, *ref)
}

func TestCheckRawBeforeExtendsAndSubstitution(t *testing.T) {
	for _, tc := range []struct{ name, child, parent string }{
		{
			"parent overwritten by child", `{"extends":"parent.json","postCreateCommand":"echo safe"}`,
			`{"postCreateCommand":"echo ${localEnv:REFUSAL_CANARY}"}`,
		},
		{"postCreateCommand", `{"postCreateCommand":"echo ${env:REFUSAL_CANARY}"}`, ""},
		{"feature option", `{"features":{"./tool":{"nested":["${localEnv:REFUSAL_CANARY}"]}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, images := request(t), &fakeImages{}
			put(t, req, req.DevcontainerPath, tc.child)
			put(t, req, "parent.json", tc.parent)
			built, err := Prepare(t.Context(), req, images)
			checkRefusal(
				t,
				built,
				err,
				spawnpolicy.Refusal{Reason: spawnpolicy.ReasonHostEnvRef, Field: "config"},
			)
			require.NotContains(t, err.Error(), "REFUSAL_CANARY")
			require.Empty(t, images.calls)
		})
	}
}

func TestCheckBeforeAndAfterSubstitution(t *testing.T) {
	req, images := request(t), &fakeImages{}
	put(t, req, req.DevcontainerPath, `{"build":{"context":"${localWorkspaceFolder}"}}`)
	source, policy, err := pathPolicy(req)
	require.NoError(t, err)
	raw, err := load(source, req.DevcontainerPath)
	require.NoError(t, err)
	err = check(raw, policy)
	require.NoError(t, err)
	built, err := Prepare(t.Context(), req, images)
	checkRefusal(
		t,
		built,
		err,
		spawnpolicy.Refusal{Reason: spawnpolicy.ReasonBuild, Field: "build.context"},
	)
	require.Empty(t, images.calls)
}

func TestRawMergedCheckRunsBeforeSubstitution(t *testing.T) {
	req := request(t)
	req.ContainerWorkspaceFolder = "/workspaces/--init"
	put(t, req, req.DevcontainerPath, `{"extends":"parent.json","image":"base:test"}`)
	put(t, req, "parent.json", `{"runArgs":["${containerWorkspaceFolderBasename}"]}`)
	built, err := Prepare(t.Context(), req, &fakeImages{})
	checkRefusal(
		t,
		built,
		err,
		spawnpolicy.Refusal{Reason: spawnpolicy.ReasonRunArg, Field: "runArgs[0]"},
	)
}

func TestPoolHomeAndRuntimeDirAreExplicit(t *testing.T) {
	req := request(t)
	checkerHome := mkdir(t, req.SourceDir, "checker-home")
	checkerRuntime := mkdir(t, req.SourceDir, "checker-runtime")
	poolHome := mkdir(t, req.SourceDir, "pool-home")
	poolRuntime := mkdir(t, req.SourceDir, "pool-runtime")
	req.Home = filepath.Join(t.TempDir(), "home-alias")
	require.NoError(t, os.Symlink(poolHome, req.Home))
	req.RuntimeDir = filepath.Join(t.TempDir(), "runtime-alias")
	require.NoError(t, os.Symlink(poolRuntime, req.RuntimeDir))
	t.Setenv("HOME", checkerHome)
	t.Setenv("XDG_RUNTIME_DIR", checkerRuntime)
	for _, source := range []string{poolHome, poolRuntime, checkerHome, checkerRuntime} {
		t.Run(filepath.Base(source), func(t *testing.T) {
			put(t, req, req.DevcontainerPath, bindDocument(source))
			built, err := Prepare(t.Context(), req, &fakeImages{})
			if source == poolHome || source == poolRuntime {
				checkRefusal(
					t,
					built,
					err,
					spawnpolicy.Refusal{Reason: spawnpolicy.ReasonDockerSocket, Field: "mounts[0]"},
				)
			} else {
				checkRefusal(
					t,
					built,
					err,
					spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: fieldMounts},
				)
			}
		})
	}
}

func TestPoolTmpDirIsExplicit(t *testing.T) {
	req := request(t)
	checkerTmp := mkdir(t, req.SourceDir, "checker-tmp")
	poolTmp := mkdir(t, req.SourceDir, "pool-tmp")
	checkerPodman := mkdir(t, checkerTmp, "podman")
	poolPodman := mkdir(t, poolTmp, "podman")
	req.TmpDir = filepath.Join(t.TempDir(), "tmp-alias")
	require.NoError(t, os.Symlink(poolTmp, req.TmpDir))
	t.Setenv("TMPDIR", checkerTmp)
	for _, source := range []string{poolPodman, checkerPodman} {
		t.Run(filepath.Base(filepath.Dir(source)), func(t *testing.T) {
			put(t, req, req.DevcontainerPath, bindDocument(source))
			built, err := Prepare(t.Context(), req, &fakeImages{})
			want := refusal(spawnpolicy.ReasonConfig, fieldMounts)
			if source == poolPodman {
				want = spawnpolicy.Refusal{
					Reason: spawnpolicy.ReasonDockerSocket,
					Field:  "mounts[0]",
				}
			}
			checkRefusal(t, built, err, want)
		})
	}
}

func TestImageResolverSuppliesImmutableID(t *testing.T) {
	req, images := request(t), &fakeImages{}
	put(t, req, req.DevcontainerPath, `{"image":"base:test"}`)
	built, err := Prepare(t.Context(), req, images)
	require.NoError(t, err)
	spec, ok := built.Spec()
	require.True(t, ok)
	require.Equal(t, "sha256:"+strings.Repeat("a", 64), spec.Image)
	require.Equal(t, req.Ref, images.calls[0].Ref)
	require.Equal(t, "base:test", images.calls[0].Image)
	images.label = `[{"id":"tool","capAdd":["NET_ADMIN"]}]`
	built, err = Prepare(t.Context(), req, images)
	checkRefusal(
		t,
		built,
		err,
		spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: "image.metadata"},
	)
}

func TestLocalExtendsOnly(t *testing.T) {
	parents := []string{
		"https://example.test/parent.json", "ghcr.io/org/config:latest", "escape.json", "loop.json",
	}
	for _, parent := range parents {
		t.Run(parent, func(t *testing.T) {
			req := request(t)
			outside := filepath.Join(t.TempDir(), "parent.json")
			require.NoError(t, os.WriteFile(outside, []byte("{}"), 0o600))
			require.NoError(t, os.Symlink(outside, filepath.Join(req.SourceDir, "escape.json")))
			require.NoError(
				t,
				os.Symlink(req.DevcontainerPath, filepath.Join(req.SourceDir, "loop.json")),
			)
			put(t, req, req.DevcontainerPath, `{"extends":"`+parent+`"}`)
			built, err := Prepare(t.Context(), req, &fakeImages{})
			checkRefusal(
				t,
				built,
				err,
				spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: fieldExtends},
			)
			require.NotContains(t, err.Error(), parent)
		})
	}
}

func mkdir(t *testing.T, dir, name string) string {
	t.Helper()
	result := filepath.Join(dir, name)
	require.NoError(t, os.Mkdir(result, 0o700))
	return result
}

func bindDocument(src string) string {
	return `{"mounts":[{"type":"bind","source":"` + filepath.ToSlash(src) + `","target":"/w"}]}`
}

func TestCheckSourceMatchesStartup(t *testing.T) {
	for _, tc := range []struct{ name, doc, field string }{
		{"image", `{"image":"base:test"}`, ""},
		{"dockerfile", `{"build":{"dockerfile":"Dockerfile"}}`, ""},
		{"no image", `{}`, fieldImage},
		{"missing parent", `{"extends":"missing.json"}`, "extends"},
		{"inherited compose", `{"extends":"base.json"}`, "dockerComposeFile"},
		{"invalid folder", `{"image":"alpine","workspaceFolder":"/outside"}`, "workspaceFolder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := request(t)
			put(t, req, req.DevcontainerPath, tc.doc)
			put(t, req, "base.json", `{"dockerComposeFile":"compose.yml"}`)
			err := CheckSource(req)
			images := &fakeImages{}
			_, startupErr := Prepare(t.Context(), req, images)
			if tc.field == "" {
				require.NoError(t, err)
				require.NoError(t, startupErr)
				require.Len(t, images.calls, 1)
				return
			}
			require.ErrorContains(t, err, tc.field)
			require.EqualError(t, startupErr, err.Error())
			require.Empty(t, images.calls)
		})
	}
}

func TestPrepareRefusesEmptyImageBeforeResolve(t *testing.T) {
	req, images := request(t), &fakeImages{}
	put(t, req, req.DevcontainerPath, `{}`)
	built, err := Prepare(t.Context(), req, images)
	checkRefusal(
		t,
		built,
		err,
		spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: fieldImage},
	)
	require.Empty(t, images.calls)
}

func TestPrepareWorkspaceFolderPrecedence(t *testing.T) {
	req := request(t)
	const declared = "/workspaces/my-app_1.2"
	const declaredConfig = `{"image":"base:test","workspaceFolder":"` + declared + `"}`
	const explicit = "/workspaces/explicit"
	for _, tc := range []struct{ name, doc, explicit, want string }{
		{"default", `{"image":"base:test"}`, "", "/workspaces/" + filepath.Base(req.SourceDir)},
		{"declared", declaredConfig, "", declared},
		{"explicit", declaredConfig, explicit, explicit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := req
			input.ContainerWorkspaceFolder = tc.explicit
			put(t, input, input.DevcontainerPath, tc.doc)
			built, err := Prepare(t.Context(), input, &fakeImages{})
			require.NoError(t, err)
			spec, ok := built.Spec()
			require.True(t, ok)
			require.Equal(t, tc.want, spec.WorkspaceFolder)
		})
	}
}

func TestBuiltOwnsEgress(t *testing.T) {
	for _, source := range []string{"request", "returned spec"} {
		t.Run(source, func(t *testing.T) {
			req := request(t)
			req.Egress = &provider.EgressSpec{Config: sidecar.Config{
				Egress: poolconfig.Egress{Allow: []poolconfig.AllowRule{
					{Host: "example.test", Ports: []int{443}},
					{Host: "other.test", Ports: []int{8443}},
				}},
				AlwaysDeny: []string{"192.0.2.0/24"},
			}}
			put(t, req, req.DevcontainerPath, `{"image":"base:test"}`)
			built, err := Prepare(t.Context(), req, &fakeImages{})
			require.NoError(t, err)
			egress := req.Egress
			if source == "returned spec" {
				spec, ok := built.Spec()
				require.True(t, ok)
				egress = spec.Egress
			}
			egress.Config.Egress.Allow[0].Host = "changed.test"
			egress.Config.Egress.Allow[0].Ports[0] = 80
			egress.Config.Egress.Allow[1].Ports[0] = 8080
			egress.Config.AlwaysDeny[0] = "198.51.100.0/24"

			spec, ok := built.Spec()
			require.True(t, ok)
			require.Equal(t, []poolconfig.AllowRule{
				{Host: "example.test", Ports: []int{443}},
				{Host: "other.test", Ports: []int{8443}},
			}, spec.Egress.Config.Egress.Allow)
			require.Equal(t, []string{"192.0.2.0/24"}, spec.Egress.Config.AlwaysDeny)
		})
	}
}
