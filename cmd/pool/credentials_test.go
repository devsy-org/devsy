package pool

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRoutesFromInjectCredentials(t *testing.T) {
	resolve := func(value string) secretResolver {
		return func(context.Context, secrets.SecretRef) (string, error) { return value, nil }
	}
	credential := poolconfig.Credential{
		Name: "model", Mode: poolconfig.ModeInject, Secret: "local:local/KEY",
		Route: &poolconfig.Route{
			Name: "llm", Upstream: "https://api.example.com", Header: "x-api-key",
		},
	}
	routes, err := routesFrom(t.Context(), []poolconfig.Credential{credential}, resolve("k\n"))
	require.NoError(t, err)
	assert.Equal(t, "k", routes["model"].Value)
	assert.NotContains(t, routes["model"].String(), "k\n")

	_, err = routesFrom(t.Context(), []poolconfig.Credential{credential}, resolve("a\nb"))
	require.ErrorContains(t, err, "one non-empty line")

	mint := poolconfig.Credential{Name: "github", Mode: poolconfig.ModeMint}
	_, err = routesFrom(t.Context(), []poolconfig.Credential{mint}, resolve("k"))
	require.ErrorContains(t, err, "only inject")
}
