package secretstore

import (
	"fmt"
	"os"

	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/pkg/config"
)

// LimitKeys reads the value of a key a limited workspace uses, from the
// environment or from Devsy's secrets.
func LimitKeys(cfg *config.Config, contextName string) func(netlimit.Key) (string, error) {
	return func(key netlimit.Key) (string, error) {
		if key.Secret == "" {
			if value := os.Getenv(key.Variable()); value != "" {
				return value, nil
			}
		}
		store, err := secrets.NewSecretStoreForConfig(cfg, Options())
		if err != nil {
			return "", err
		}
		name := key.Secret
		if name == "" {
			name = key.Variable()
		}
		value, err := store.Get(contextName, name)
		if err != nil {
			return "", fmt.Errorf(
				"set %s, or save it with 'devsy secret set %s': %w", key.Variable(), name, err)
		}
		return value, nil
	}
}
