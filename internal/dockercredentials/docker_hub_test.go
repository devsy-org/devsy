//go:build !windows

package dockercredentials

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const exactKeyStoreHelper = `#!/bin/sh
if [ "$1" = get ] && [ "$(cat)" = "https://index.docker.io/v1/" ]; then
	echo '{"ServerURL":"https://index.docker.io/v1/","Username":"hubuser","Secret":"hubsecret"}'
	exit 0
fi
echo "credentials not found in native keychain"
exit 1
`

func isolatedDockerHost(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	dockerDir := filepath.Join(home, ".docker")
	require.NoError(t, os.MkdirAll(dockerDir, 0o700))
	t.Setenv("HOME", home)
	t.Setenv("DOCKER_CONFIG", dockerDir)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	return home
}

func hostCredentialsServer(t *testing.T) int {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := &Request{}
		if err := json.NewDecoder(r.Body).Decode(request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		creds, err := GetAuthConfig(request.ServerURL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(creds) //nolint:gosec // test fixture credential
	}))
	t.Cleanup(server.Close)
	return parsePort(server.URL)
}

func TestHelperGetsDockerHubLoginFromCredentialStore(t *testing.T) {
	home := isolatedDockerHost(t)
	bin := t.TempDir()
	//nolint:gosec // the fake credential helper must be executable
	require.NoError(t, os.WriteFile(
		filepath.Join(bin, "docker-credential-exactkey"), []byte(exactKeyStoreHelper), 0o700,
	))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(
		filepath.Join(home, ".docker", "config.json"), []byte(`{"credsStore":"exactkey"}`), 0o600,
	))

	username, secret, err := NewHelper(hostCredentialsServer(t)).Get("https://index.docker.io/v1/")

	require.NoError(t, err)
	assert.Equal(t, "hubuser", username)
	assert.Equal(t, "hubsecret", secret)
}

func TestHelperGetsDockerHubLoginFromPodmanAuthFile(t *testing.T) {
	home := isolatedDockerHost(t)
	authDir := filepath.Join(home, ".config", "containers")
	require.NoError(t, os.MkdirAll(authDir, 0o700))
	authFile := filepath.Join(authDir, "auth.json")
	auth := base64.StdEncoding.EncodeToString([]byte("podmanuser:podmansecret"))
	require.NoError(t, os.WriteFile(
		authFile, []byte(`{"auths":{"docker.io":{"auth":"`+auth+`"}}}`), 0o600,
	))

	username, secret, err := NewHelper(hostCredentialsServer(t)).Get("https://index.docker.io/v1/")

	require.NoError(t, err)
	assert.Equal(t, "podmanuser", username)
	assert.Equal(t, "podmansecret", secret)
}
