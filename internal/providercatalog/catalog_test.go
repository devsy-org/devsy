package providercatalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func serve(t *testing.T, status int, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestLoadFromConfiguredURL(t *testing.T) {
	t.Setenv(config.EnvProviderCatalogURL, serve(t, http.StatusOK, `{"schemaVersion":1,"providers":[
		{"name":"zeta","source":"acme/zeta-releases"},
		{"name":"alpha","source":"acme/tools"},
		{"name":"alpha","source":"acme/other"},
		{"name":"Bad Name","source":"acme/x"},
		{"name":"url","source":"https://example.com/provider.yaml"}
	]}`))

	catalog, err := Load(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha", "zeta"}, catalog.Names())
	source, ok := catalog.Source("alpha")
	assert.True(t, ok)
	assert.Equal(t, "acme/tools", source)
	_, ok = catalog.Source("missing")
	assert.False(t, ok)
}

func TestLoadRejectsBrokenConfiguredCatalog(t *testing.T) {
	for name, response := range map[string]struct {
		status int
		body   string
	}{
		"missing":        {http.StatusNotFound, ""},
		"not json":       {http.StatusOK, "<html>"},
		"newer schema":   {http.StatusOK, `{"schemaVersion":2,"providers":[{"name":"a","source":"a/b"}]}`},
		"no usable rows": {http.StatusOK, `{"schemaVersion":1,"providers":[]}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(config.EnvProviderCatalogURL, serve(t, response.status, response.body))
			_, err := Load(context.Background())
			require.Error(t, err)
		})
	}
}

func TestEmbeddedCatalog(t *testing.T) {
	catalog, err := parse(embedded)
	require.NoError(t, err)
	assert.Len(t, catalog.Names(), 16)
	for _, name := range catalog.Names() {
		source, _ := catalog.Source(name)
		assert.Equal(t, "devsy-org/devsy-provider-"+name, source)
	}
}

func TestLoadIgnoresUnknownFields(t *testing.T) {
	t.Setenv(
		config.EnvProviderCatalogURL,
		serve(t, http.StatusOK, `{"schemaVersion":1,"generatedAt":"2027-01-01",
		"providers":[{"name":"aws","source":"acme/releases","version":"v1.2.3","download":{"url":"https://example.com"}}]}`),
	)

	catalog, err := Load(context.Background())
	require.NoError(t, err)
	source, ok := catalog.Source("aws")
	assert.True(t, ok)
	assert.Equal(t, "acme/releases", source)
}
