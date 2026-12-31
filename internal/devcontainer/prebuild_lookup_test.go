package devcontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/feature"
	dockerdriver "github.com/devsy-org/devsy/internal/driver/docker"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/provider"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	prebuildRegistryHost  = "prebuild.example"
	prebuildRepository    = prebuildRegistryHost + "/team/workspace"
	prebuildHash          = "test-hash"
	prebuildReference     = prebuildRepository + ":" + prebuildHash
	prebuildManifests     = "/v2/team/workspace/manifests/"
	prebuildTagPath       = prebuildManifests + prebuildHash
	prebuildBlobPrefix    = "/v2/team/workspace/blobs/"
	prebuildDockerRuntime = "docker"
	prebuildLocalMiss     = "echo 'Error response from daemon: No such image' >&2\nexit 1"
	prebuildARMConfig     = `{"architecture":"arm64","os":"linux","config":{
		"User":"arm-user","Env":["PLATFORM=arm64"],"Labels":{"platform":"arm64"},
		"Entrypoint":["/init"],"Cmd":["run"]}}`
)

func TestPrebuildReusesSelectedARMImage(t *testing.T) {
	for _, backend := range []string{prebuildDockerRuntime, "registry"} {
		t.Run(backend, func(t *testing.T) {
			registry := installPrebuildRegistry(t, prebuildARMConfig)
			r := &runner{driver: &mockDriver{}}
			if backend == prebuildDockerRuntime {
				r.imageBackend = newPrebuildDockerBackend(t, prebuildLocalMiss)
			}

			result, err := r.findPrebuildImage(t.Context(), testPrebuildParams())
			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, prebuildReference, result.ImageName)
			assert.Equal(t, &config.ImageDetails{
				ID: prebuildReference,
				Config: config.ImageDetailsConfig{
					User:       "arm-user",
					Env:        []string{"PLATFORM=arm64"},
					Labels:     map[string]string{"platform": arm64},
					Entrypoint: []string{"/init"},
					Cmd:        []string{"run"},
				},
			}, result.ImageDetails)
			assert.Equal(t, registry.configFetchRequests(), registry.requests)
		})
	}
}

func TestPrebuildKeepsLocalAndExplicitImageDetails(t *testing.T) {
	t.Run("Docker local hit", func(t *testing.T) {
		registry := installPrebuildRegistry(t, prebuildARMConfig)
		r := &runner{
			imageBackend: newPrebuildDockerBackend(
				t,
				`echo '[{"Id":"local-id","Config":{"User":"local-user"}}]'`,
			),
		}

		details, err := r.lookupPrebuildImage(t.Context(), prebuildReference, arm64)
		require.NoError(t, err)
		assert.Equal(t, &config.ImageDetails{
			ID:     "local-id",
			Config: config.ImageDetailsConfig{User: "local-user"},
		}, details)
		assert.Equal(t, []string{prebuildTagPath, registry.childPath}, registry.requests)
	})

	t.Run("explicit backend", func(t *testing.T) {
		registry := installPrebuildRegistry(t, prebuildARMConfig)
		want := &config.ImageDetails{ID: "backend-id"}
		r := &runner{imageBackend: &separateImages{details: want}}

		details, err := r.lookupPrebuildImage(t.Context(), prebuildReference, arm64)
		require.NoError(t, err)
		assert.Same(t, want, details)
		assert.Equal(t, []string{prebuildTagPath, registry.childPath}, registry.requests)
	})
}

func TestPrebuildRejectsMissingPlatform(t *testing.T) {
	registry := installPrebuildRegistry(t, prebuildARMConfig)
	r := &runner{imageBackend: newPrebuildDockerBackend(t, `echo '[{"Id":"local-id"}]'`)}

	details, err := r.lookupPrebuildImage(t.Context(), prebuildReference, "amd64")
	require.Error(t, err)
	assert.Contains(t, prebuildMissReason(err, "amd64"), "no linux/amd64 variant")
	assert.Nil(t, details)
	assert.Equal(t, []string{prebuildTagPath}, registry.requests)
}

func TestPrebuildRejectsUnusableConfig(t *testing.T) {
	const htmlBody = "<html>registry error page</html>"
	cases := []struct {
		name   string
		body   string
		status int
		want   string
	}{
		{
			name:   "missing config",
			body:   htmlBody,
			status: http.StatusNotFound,
			want:   "unexpected status code 404 Not Found",
		},
		{name: "malformed config", body: "{", status: http.StatusOK, want: "config file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registry := installPrebuildRegistry(t, tc.body)
			registry.configStatus = tc.status
			r := &runner{imageBackend: newPrebuildDockerBackend(t, prebuildLocalMiss)}

			details, err := r.lookupPrebuildImage(t.Context(), prebuildReference, arm64)
			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), htmlBody)
			assert.Nil(t, details)
			assert.Equal(t, registry.configFetchRequests(), registry.requests)
		})
	}
}

func TestPrebuildHonorsCancellation(t *testing.T) {
	t.Run("before resolving", func(t *testing.T) {
		registry := installPrebuildRegistry(t, prebuildARMConfig)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r := &runner{}

		result, err := r.findPrebuildImage(ctx, testPrebuildParams())
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, result)
		assert.Empty(t, registry.requests)
	})

	t.Run("during config fetch", func(t *testing.T) {
		registry := installPrebuildRegistry(t, prebuildARMConfig)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		registry.cancelConfig = cancel
		r := &runner{imageBackend: newPrebuildDockerBackend(t, prebuildLocalMiss)}

		result, err := r.findPrebuildImage(ctx, testPrebuildParams())
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, result)
		require.ErrorIs(t, registry.configContextErr, context.Canceled)
		assert.Equal(t, registry.configFetchRequests(), registry.requests)
	})
}

func testPrebuildParams() *prebuildLookupParams {
	return &prebuildLookupParams{
		parsedConfig:      &config.SubstitutedConfig{},
		extendedBuildInfo: &feature.ExtendedBuildInfo{},
		options: provider.BuildOptions{
			PrebuildRepositories: []string{prebuildRepository},
		},
		prebuildHash: prebuildHash,
		targetArch:   arm64,
	}
}

func newPrebuildDockerBackend(t *testing.T, script string) driver.ImageBackend {
	t.Helper()
	d, err := dockerdriver.NewDockerDriver(&provider.AgentWorkspaceInfo{
		Workspace: &provider.Workspace{},
		Agent: provider.ProviderAgentConfig{Docker: provider.ProviderDockerDriverConfig{
			Runtime: prebuildDockerRuntime,
			Path:    composeScript(t, script).Command,
		}},
	})
	require.NoError(t, err)
	return d
}

type prebuildRegistry struct {
	childPath        string
	configPath       string
	index            string
	child            string
	configBody       string
	configStatus     int
	cancelConfig     context.CancelFunc
	configContextErr error
	requests         []string
}

func installPrebuildRegistry(t *testing.T, configBody string) *prebuildRegistry {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DOCKER_CONFIG", home)
	t.Setenv("REGISTRY_AUTH_FILE", "")
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", home)

	cfg := prebuildDescriptor(t, types.OCIConfigJSON, configBody)
	child, err := json.Marshal(v1.Manifest{
		SchemaVersion: 2,
		MediaType:     types.OCIManifestSchema1,
		Config:        cfg,
		Layers:        []v1.Descriptor{},
	})
	require.NoError(t, err)
	childDesc := prebuildDescriptor(t, types.OCIManifestSchema1, string(child))
	childDesc.Platform = &v1.Platform{Architecture: arm64, OS: goosLinux}
	index, err := json.Marshal(v1.IndexManifest{
		SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: []v1.Descriptor{childDesc},
	})
	require.NoError(t, err)

	registry := &prebuildRegistry{
		childPath:    prebuildManifests + childDesc.Digest.String(),
		configPath:   prebuildBlobPrefix + cfg.Digest.String(),
		index:        string(index),
		child:        string(child),
		configBody:   configBody,
		configStatus: http.StatusOK,
	}
	original := remote.DefaultTransport
	remote.DefaultTransport = registry
	t.Cleanup(func() { remote.DefaultTransport = original })
	return registry
}

func prebuildDescriptor(t *testing.T, mediaType types.MediaType, body string) v1.Descriptor {
	t.Helper()
	digest, size, err := v1.SHA256(strings.NewReader(body))
	require.NoError(t, err)
	return v1.Descriptor{MediaType: mediaType, Size: size, Digest: digest}
}

func (r *prebuildRegistry) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.URL.Host != prebuildRegistryHost {
		return nil, fmt.Errorf("unexpected registry request: %s %s", req.Method, req.URL)
	}
	if req.URL.Path == "/v2/" {
		return prebuildResponse(req, http.StatusOK, "", ""), nil
	}

	r.requests = append(r.requests, req.URL.Path)
	switch req.URL.Path {
	case prebuildTagPath:
		return prebuildResponse(req, http.StatusOK, types.OCIImageIndex, r.index), nil
	case r.childPath:
		return prebuildResponse(req, http.StatusOK, types.OCIManifestSchema1, r.child), nil
	case r.configPath:
		return r.serveConfig(req)
	default:
		return nil, fmt.Errorf("unexpected registry path: %s", req.URL.Path)
	}
}

func (r *prebuildRegistry) serveConfig(req *http.Request) (*http.Response, error) {
	if r.cancelConfig != nil {
		r.cancelConfig()
		r.configContextErr = req.Context().Err()
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	return prebuildResponse(req, r.configStatus, types.OCIConfigJSON, r.configBody), nil
}

func (r *prebuildRegistry) configFetchRequests() []string {
	return []string{prebuildTagPath, r.childPath, r.configPath}
}

func prebuildResponse(
	req *http.Request,
	status int,
	mediaType types.MediaType,
	body string,
) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{string(mediaType)}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}
