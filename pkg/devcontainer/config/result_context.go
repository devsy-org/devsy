package config

import "strings"

func ResultSubstitutionContext(
	ctx *SubstitutionContext,
	raw *DevContainerConfig,
) *SubstitutionContext {
	if ctx == nil {
		return nil
	}

	result := *ctx
	result.Env = buildPathEnv(ctx.Env, raw)

	return &result
}

func buildPathEnv(env map[string]string, raw *DevContainerConfig) map[string]string {
	kept := map[string]string{}
	if raw == nil {
		return kept
	}

	fields := []string{raw.GetContext(), raw.GetDockerfile(), raw.Image, raw.Service}
	fields = append(fields, raw.DockerComposeFile...)
	fields = append(fields, raw.RunServices...)
	for _, field := range fields {
		for _, match := range snapshotLocalEnv.FindAllStringSubmatch(field, -1) {
			for name, value := range env {
				if strings.EqualFold(name, match[1]) {
					kept[name] = value
				}
			}
		}
	}

	return kept
}
