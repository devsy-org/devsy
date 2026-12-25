package clierr

import (
	"slices"
	"strings"
)

const (
	CodeDiskFull               Code = "disk_full"
	CodeLifecycleCommandFailed Code = "lifecycle_command_failed"
	CodeDockerNotInstalled     Code = "docker_not_installed"
	CodeDockerPermissionDenied Code = "docker_permission_denied"
	CodePortInUse              Code = "port_in_use"
	CodeImageNotFound          Code = "image_not_found"
	CodeRegistryAuthFailed     Code = "registry_auth_failed"
	CodeRegistryUnreachable    Code = "registry_unreachable"
)

const causeContextKey = "cause"

var registryOperations = []string{
	"pull image",
	"retrieve image",
	"get image config",
	"fetch features",
}

type startFailure struct {
	code         Code
	registryOnly bool
	symptoms     []string
	hint         string
}

var startFailures = []startFailure{
	{
		code:     CodeDiskFull,
		symptoms: []string{"no space left on device"},
		hint: "Free some disk space where Docker or the provider stores its data, " +
			"then try again.",
	},
	{
		code:     CodeLifecycleCommandFailed,
		symptoms: []string{`command: command "`, `commands: command "`},
		hint: "Read the setup output and fix the command in devcontainer.json. " +
			"Then rebuild with `devsy workspace up <workspace> --recreate`: " +
			"a plain retry runs the commands the container was created with.",
	},
	{
		code:     CodeDockerNotInstalled,
		symptoms: []string{`exec: "docker": executable file not found`},
		hint:     "Install Docker, or set the Docker path in the provider options.",
	},
	{
		code:     CodeDockerPermissionDenied,
		symptoms: []string{"permission denied while trying to connect to the docker"},
		hint: "Add your user to the docker group and sign in again, " +
			"or set DOCKER_ELEVATION in the provider options.",
	},
	{
		code:     CodePortInUse,
		symptoms: []string{"port is already allocated", "address already in use"},
		hint: "Stop what is using the port, or change it in devcontainer.json, " +
			"then try again.",
	},
	{
		code:     CodeImageNotFound,
		symptoms: []string{"manifest_unknown", "manifest unknown", "name_unknown"},
		hint:     "Check the image name and tag in devcontainer.json.",
	},
	{
		code:     CodeRegistryAuthFailed,
		symptoms: []string{"pull access denied"},
		hint:     registrySignInHint,
	},
	{
		code:         CodeRegistryAuthFailed,
		registryOnly: true,
		symptoms:     []string{"401 unauthorized", "denied:", "authentication required"},
		hint:         registrySignInHint,
	},
	{
		code:         CodeRegistryUnreachable,
		registryOnly: true,
		symptoms: []string{
			"dial tcp", "no such host", "unexpected eof", "connection reset",
			"i/o timeout", "tls handshake timeout",
		},
		hint: "Check the network connection to the registry, then try again.",
	},
}

const registrySignInHint = "Check the image or feature name. If it is private, " +
	"sign in to its registry with `docker login`, then try again."

func matchStartFailure(message string) (code Code, hint string) {
	message = strings.ToLower(message)
	contains := func(text string) bool { return strings.Contains(message, text) }
	registry := slices.ContainsFunc(registryOperations, contains)
	for _, candidate := range startFailures {
		if candidate.registryOnly && !registry {
			continue
		}
		if slices.ContainsFunc(candidate.symptoms, contains) {
			return candidate.code, candidate.hint
		}
	}
	return "", ""
}

// IsStartFailure reports a code recognised from the message of an otherwise
// unclassified error.
func IsStartFailure(code Code) bool {
	return slices.ContainsFunc(startFailures, func(f startFailure) bool { return f.code == code })
}
