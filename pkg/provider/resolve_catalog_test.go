package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
)

func TestShortNameSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(
			[]byte(`{"schemaVersion":1,"providers":[{"name":"aws","source":"acme/releases"}]}`),
		)
	}))
	t.Cleanup(server.Close)
	t.Setenv(config.EnvProviderCatalogURL, server.URL)

	assert.Equal(t, "acme/releases", shortNameSource(context.Background(), "aws"))
	assert.Equal(
		t,
		"devsy-org/devsy-provider-other",
		shortNameSource(context.Background(), "other"),
	)
}
