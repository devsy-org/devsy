package compare

import (
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
)

type SecretLookup func(name string) (string, error)

func SecretTarget(spec string) (name, target string, ok bool) {
	parts := strings.Split(spec, ",")
	name = strings.TrimSpace(parts[0])
	target = name
	for _, part := range parts[1:] {
		key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch {
		case key == "target":
			target = value
		case key == "type" && value != "env":
			return "", "", false
		}
	}
	if strings.Contains(name, ":") || !batch.ValidEnvName(target) {
		return "", "", false
	}
	return name, target, true
}

func (r *Runner) environment(c *Comparison) ([]string, error) {
	env, err := batch.PassedEnv(c.Options.PassEnv)
	if err != nil {
		return nil, err
	}
	for _, spec := range c.Options.Secrets {
		name, target, ok := SecretTarget(spec)
		if !ok || r.Secret == nil {
			continue
		}
		value, err := r.Secret(name)
		if err != nil {
			return nil, fmt.Errorf("read secret %s: %w", name, err)
		}
		env = append(env, target+"="+value)
	}
	return env, nil
}
