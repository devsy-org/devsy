package pool

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/cmd/internal/secretstore"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/pkg/config"
)

type secretResolver func(context.Context, secrets.SecretRef) (string, error)

func resolveRoutes(
	ctx context.Context, pool *poolconfig.Pool, contextName string,
) (map[string]egress.Route, error) {
	if len(pool.Spec.Credentials) == 0 {
		return nil, nil
	}
	devsyConfig, err := config.LoadConfig(contextName, "")
	if err != nil {
		return nil, fmt.Errorf("load devsy config: %w", err)
	}
	resolver, err := secrets.NewResolverForConfig(devsyConfig, secretstore.Options())
	if err != nil {
		return nil, err
	}
	return routesFrom(ctx, pool.Spec.Credentials,
		func(ctx context.Context, ref secrets.SecretRef) (string, error) {
			secret, err := resolver.Resolve(ctx, ref)
			return secret.Value, err
		})
}

func routesFrom(
	ctx context.Context, credentials []poolconfig.Credential, resolve secretResolver,
) (map[string]egress.Route, error) {
	routes := make(map[string]egress.Route, len(credentials))
	for _, c := range credentials {
		if c.Mode != poolconfig.ModeInject || c.Route == nil {
			return nil, fmt.Errorf(
				"credential %q: only inject credentials are supported yet", c.Name)
		}
		ref, err := secrets.ParseRef(c.Secret)
		if err != nil {
			return nil, fmt.Errorf("credential %q: invalid secret reference", c.Name)
		}
		value, err := resolve(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("credential %q: %w", c.Name, err)
		}
		value = strings.TrimRight(value, "\r\n")
		if value == "" || strings.ContainsAny(value, "\r\n\x00") {
			return nil, errors.New(
				"credential " + c.Name + ": the secret must be one non-empty line")
		}
		routes[c.Name] = egress.Route{
			Name: c.Route.Name, Upstream: c.Route.Upstream,
			Header: c.Route.Header, Prefix: c.Route.Prefix, Value: value,
			Allow: c.Route.Allow,
		}
	}
	return routes, nil
}
