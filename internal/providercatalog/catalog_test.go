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
	assert.Contains(t, catalog.Names(), "incus")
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

func TestDevsyRangeUsesTheNewestThresholdAtOrBelowTheVersion(t *testing.T) {
	catalog, err := parse([]byte(`{"schemaVersion":1,"providers":[
		{"name":"aws","source":"devsy-org/devsy-provider-aws","requires":[
			{"from":"2.0.0","devsy":">=2.0.0"},
			{"from":"1.6.0","devsy":">=1.34.0"},
			{"from":"1.7.0","devsy":"not a range"},
			{"from":"soon","devsy":">=9.0.0"}
		]},
		{"name":"ssh","source":"devsy-org/devsy-provider-ssh"}
	]}`))
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"v1.5.1": "",
		"v1.6.0": ">=1.34.0",
		"1.9.3":  ">=1.34.0",
		"v2.1.0": ">=2.0.0",
		"latest": "",
	}
	for providerVersion, want := range cases {
		got := catalog.DevsyRange("github.com/devsy-org/devsy-provider-aws", providerVersion)
		if got != want {
			t.Errorf("version %s: got %q, want %q", providerVersion, got, want)
		}
	}
	if got := catalog.DevsyRange("github.com/devsy-org/devsy-provider-ssh", "v1.0.0"); got != "" {
		t.Errorf("provider without thresholds: got %q", got)
	}
	if got := catalog.DevsyRange("github.com/someone/else", "v1.0.0"); got != "" {
		t.Errorf("provider outside the list: got %q", got)
	}
}

func TestRetiredProvidersLeaveTheListButKeepTheirSource(t *testing.T) {
	catalog, err := parse([]byte(`{"schemaVersion":1,"providers":[
		{"name":"old","source":"devsy-org/devsy-provider-old","status":"retired",
		 "replacedBy":"new","message":"The service closed."},
		{"name":"new","source":"devsy-org/devsy-provider-new"},
		{"name":"fading","source":"devsy-org/devsy-provider-fading","status":"deprecated",
		 "replacedBy":"nowhere"},
		{"name":"future","source":"devsy-org/devsy-provider-future","status":"something-new"}
	]}`))
	require.NoError(t, err)

	assert.Equal(t, []string{"fading", "future", "new"}, catalog.Names())

	source, ok := catalog.Source("old")
	assert.True(t, ok)
	assert.Equal(t, "devsy-org/devsy-provider-old", source)

	old, ok := catalog.Entry("old")
	require.True(t, ok)
	assert.Equal(t, StatusRetired, old.Status)
	assert.Equal(t, "new", old.ReplacedBy)

	fading, _ := catalog.Entry("fading")
	assert.Empty(t, fading.ReplacedBy, "a replacement outside the list is dropped")
}
