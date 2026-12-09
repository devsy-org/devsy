package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const tlsTestHost = "https://platform.example.test"

func writeStoredConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func readStoredConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // G304 -- test file
	require.NoError(t, err)
	stored := map[string]any{}
	require.NoError(t, json.Unmarshal(raw, &stored))
	return stored
}

// Every InitClientFromPath caller builds its REST config from the stored file,
// so this is where a legacy insecure=true must stop skipping verification.
func TestStoredInsecureNeedsExplicitOptIn(t *testing.T) {
	tests := map[string]struct {
		stored string
		skip   bool
	}{
		"legacy insecure without marker verifies": {
			stored: `{"host":"` + tlsTestHost + `","accesskey":"k","insecure":true}`,
			skip:   false,
		},
		"insecure with marker skips verification": {
			stored: `{"host":"` + tlsTestHost + `","accesskey":"k","insecure":true,"tlsInsecureOptIn":true}`,
			skip:   true,
		},
		"marker without insecure verifies": {
			stored: `{"host":"` + tlsTestHost + `","accesskey":"k","tlsInsecureOptIn":true}`,
			skip:   false,
		},
		"verified login verifies": {
			stored: `{"host":"` + tlsTestHost + `","accesskey":"k"}`,
			skip:   false,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c, err := NewClientFromPath(writeStoredConfig(t, tt.stored))
			require.NoError(t, err)

			restConfig, err := c.ManagementConfig()

			require.NoError(t, err)
			assert.Equal(t, tt.skip, restConfig.Insecure)
			assert.Equal(t, tt.skip, c.Config().SkipTLSVerify())
		})
	}
}

func TestLoginRawWritesAndClearsInsecureOptIn(t *testing.T) {
	path := writeStoredConfig(t, `{"host":"`+tlsTestHost+`","accesskey":"k","insecure":true}`)
	c, err := NewClientFromPath(path)
	require.NoError(t, err)

	// Same host and key: only the TLS choice changes, and it must still be saved.
	require.NoError(t, c.LoginRaw(tlsTestHost, "k", true))

	stored := readStoredConfig(t, path)
	assert.Equal(t, true, stored["insecure"])
	assert.Equal(t, true, stored["tlsInsecureOptIn"])

	require.NoError(t, c.LoginRaw(tlsTestHost, "k", false))

	stored = readStoredConfig(t, path)
	assert.NotContains(t, stored, "insecure")
	assert.NotContains(t, stored, "tlsInsecureOptIn")
}

func TestLoginWithAccessKeyWritesBothFieldsWhenInsecure(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"kind":"Self","apiVersion":"management.devsy.sh/v1"}`))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	c, err := NewClientFromPath(path)
	require.NoError(t, err)

	require.NoError(t, c.LoginWithAccessKey(server.URL, "k", true, true))

	assert.Positive(t, hits.Load())
	stored := readStoredConfig(t, path)
	assert.Equal(t, true, stored["insecure"])
	assert.Equal(t, true, stored["tlsInsecureOptIn"])
}
