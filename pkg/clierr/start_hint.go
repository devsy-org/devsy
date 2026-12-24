package clierr

import (
	"slices"
	"strings"
)

var registryOperations = []string{
	"pull image",
	"retrieve image",
	"get image config",
	"fetch features",
}

var startHints = []struct {
	registryOnly bool
	symptoms     []string
	hint         string
}{
	{
		symptoms: []string{"no space left on device"},
		hint: "Free some disk space where Docker or the provider stores its data, " +
			"then run the command again.",
	},
	{
		registryOnly: true,
		symptoms:     []string{"401 unauthorized", "denied:", "authentication required"},
		hint: "Check the image or feature name. If it is private, sign in to its registry " +
			"with `docker login`, then run the command again.",
	},
	{
		registryOnly: true,
		symptoms: []string{
			"dial tcp", "no such host", "unexpected eof", "connection reset",
			"i/o timeout", "tls handshake timeout",
		},
		hint: "Check the network connection to the registry, then run the command again.",
	},
}

func startHint(message string) string {
	message = strings.ToLower(message)
	contains := func(text string) bool { return strings.Contains(message, text) }
	registry := slices.ContainsFunc(registryOperations, contains)
	for _, candidate := range startHints {
		if candidate.registryOnly && !registry {
			continue
		}
		if slices.ContainsFunc(candidate.symptoms, contains) {
			return candidate.hint
		}
	}
	return ""
}
