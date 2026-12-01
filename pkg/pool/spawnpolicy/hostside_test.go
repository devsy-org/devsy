package spawnpolicy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fieldInit     = "initializeCommand"
	fieldAppPort  = "appPort"
	fieldFwd      = "forwardPorts"
	fieldCEnv     = "containerEnv"
	fieldREnv     = "remoteEnv"
	dockerHost    = "DOCKER_HOST"
	capAllName    = "ALL"
	argCapAllFlag = "--cap-add=ALL"
	envHTTPSProxy = "HTTPS_PROXY"
	fieldAppPort0 = "appPort[0]"
	leakProbe     = "probe-7f3a-value"
)

var hostSideCases = []checkCase{
	{name: "no initializeCommand", s: Settings{InitializeCommand: ""}},
	{name: "empty list", s: Settings{InitializeCommand: []string{}}},
	{name: "nil map", s: Settings{DockerComposeFile: map[string]string(nil)}},
	{
		name:   "initializeCommand string",
		s:      Settings{InitializeCommand: "make setup"},
		reason: ReasonInitializeCmd,
		field:  fieldInit,
	},
	{
		name:   "initializeCommand list",
		s:      Settings{InitializeCommand: []string{"sh", "-c", "x"}},
		reason: ReasonInitializeCmd,
		field:  fieldInit,
	},
	{
		name:   "initializeCommand object",
		s:      Settings{InitializeCommand: map[string]any{"a": "b"}},
		reason: ReasonInitializeCmd,
		field:  fieldInit,
	},
	{
		name:   "initializeCommand unknown type",
		s:      Settings{InitializeCommand: 7},
		reason: ReasonInitializeCmd,
		field:  fieldInit,
	},
	{
		name:   "compose file string",
		s:      Settings{DockerComposeFile: "compose.yml"},
		reason: ReasonCompose,
		field:  "dockerComposeFile",
	},
	{
		name:   "compose file list",
		s:      Settings{DockerComposeFile: []string{"a.yml", "b.yml"}},
		reason: ReasonCompose,
		field:  "dockerComposeFile",
	},
	{name: "compose service", s: Settings{Service: "web"}, reason: ReasonCompose, field: "service"},
	{
		name:   "build option network",
		s:      Settings{BuildOptions: []string{"--network=host"}},
		reason: ReasonBuild,
		field:  "build.options",
	},
	{
		name:   "build option secret",
		s:      Settings{BuildOptions: []string{"--secret", "id=k,src=/x"}},
		reason: ReasonBuild,
		field:  "build.options",
	},
	{
		name:   "build cacheFrom",
		s:      Settings{BuildCacheFrom: []string{"registry.example/x"}},
		reason: ReasonBuild,
		field:  "build.cacheFrom",
	},
	{name: "capDrop names", s: Settings{CapDrop: []string{capAllName, "NET_RAW", "sys_admin"}}},
	{
		name:   "capDrop flag form",
		s:      Settings{CapDrop: []string{capAllName, argCapAllFlag}},
		reason: ReasonCapDrop,
		field:  "capDrop[1]",
	},
	{
		name:   "capDrop empty",
		s:      Settings{CapDrop: []string{""}},
		reason: ReasonCapDrop,
		field:  "capDrop[0]",
	},
	{
		name:   "capDrop padded",
		s:      Settings{CapDrop: []string{" ALL"}},
		reason: ReasonCapDrop,
		field:  "capDrop[0]",
	},
}

func TestHostSideSettings(t *testing.T) {
	t.Parallel()
	runCases(t, hostSideCases)
}

var envCases = []checkCase{
	{
		name:   "equals sign in key",
		s:      Settings{ContainerEnv: map[string]string{"LANG=C": "x"}},
		reason: ReasonEnv,
		field:  fieldCEnv,
	},
	{
		name:   "NUL in key",
		s:      Settings{RemoteEnv: map[string]string{"A\x00B": "x"}},
		reason: ReasonEnv,
		field:  fieldREnv,
	},
	{
		name: "plain env",
		s:    Settings{ContainerEnv: map[string]string{"LANG": "C", "DOCKERFILE": "x"}},
	},
	{name: "hostname-like", s: Settings{RemoteEnv: map[string]string{"PROXYMODE": "x"}}},
	{
		name:   "DOCKER_HOST",
		s:      Settings{ContainerEnv: map[string]string{dockerHost: "tcp://x"}},
		reason: ReasonEnv,
		field:  fieldCEnv,
	},
	{
		name:   "docker host lower case",
		s:      Settings{ContainerEnv: map[string]string{"docker_host": "x"}},
		reason: ReasonEnv,
		field:  fieldCEnv,
	},
	{
		name:   "DOCKER_CONTEXT",
		s:      Settings{RemoteEnv: map[string]string{"Docker_Context": "x"}},
		reason: ReasonEnv,
		field:  fieldREnv,
	},
	{
		name:   "DOCKER_CONFIG",
		s:      Settings{ContainerEnv: map[string]string{"DOCKER_CONFIG": "/x"}},
		reason: ReasonEnv,
		field:  fieldCEnv,
	},
	{
		name:   envHTTPSProxy,
		s:      Settings{ContainerEnv: map[string]string{envHTTPSProxy: "x"}},
		reason: ReasonEnv,
		field:  fieldCEnv,
	},
	{
		name:   "http_proxy lower case",
		s:      Settings{RemoteEnv: map[string]string{"http_proxy": "x"}},
		reason: ReasonEnv,
		field:  fieldREnv,
	},
	{
		name:   "NO_PROXY",
		s:      Settings{ContainerEnv: map[string]string{"no_proxy": "*"}},
		reason: ReasonEnv,
		field:  fieldCEnv,
	},
	{
		name:   "ALL_PROXY padded",
		s:      Settings{ContainerEnv: map[string]string{" ALL_PROXY ": "x"}},
		reason: ReasonEnv,
		field:  fieldCEnv,
	},
}

func TestEnvKeys(t *testing.T) {
	t.Parallel()
	runCases(t, envCases)
}

var portCases = []checkCase{
	{name: "no ports", s: Settings{}},
	{name: "whole numbers", s: Settings{AppPort: []any{3000, int64(8080), float64(65535), 1.0}}},
	{name: "forward ports", s: Settings{ForwardPorts: []any{22, 443.0}}},
	{
		name:   "string port",
		s:      Settings{AppPort: []any{"3000"}},
		reason: ReasonPublish,
		field:  fieldAppPort0,
	},
	{
		name:   "host and port",
		s:      Settings{ForwardPorts: []any{80, "0.0.0.0:8080"}},
		reason: ReasonPublish,
		field:  "forwardPorts[1]",
	},
	{
		name:   "label",
		s:      Settings{ForwardPorts: []any{"db:5432"}},
		reason: ReasonPublish,
		field:  "forwardPorts[0]",
	},
	{
		name:   "range string",
		s:      Settings{AppPort: []any{"8000-8010"}},
		reason: ReasonPublish,
		field:  fieldAppPort0,
	},
	{name: "zero", s: Settings{AppPort: []any{0}}, reason: ReasonPublish, field: fieldAppPort0},
	{
		name:   "negative",
		s:      Settings{AppPort: []any{-1}},
		reason: ReasonPublish,
		field:  fieldAppPort0,
	},
	{
		name:   "too high",
		s:      Settings{ForwardPorts: []any{65536}},
		reason: ReasonPublish,
		field:  "forwardPorts[0]",
	},
	{
		name:   "fraction",
		s:      Settings{AppPort: []any{80.5}},
		reason: ReasonPublish,
		field:  fieldAppPort0,
	},
	{
		name:   "bool",
		s:      Settings{AppPort: []any{true}},
		reason: ReasonPublish,
		field:  fieldAppPort0,
	},
	{
		name:   "nil entry",
		s:      Settings{AppPort: []any{nil}},
		reason: ReasonPublish,
		field:  fieldAppPort0,
	},
}

func TestPorts(t *testing.T) {
	t.Parallel()
	runCases(t, portCases)
}

func TestPortListCap(t *testing.T) {
	t.Parallel()
	ports := make([]any, 32)
	for i := range ports {
		ports[i] = 1000 + i
	}
	require.Len(t, append(ports, 9999), 33)
	require.NoError(t, Check(Settings{ForwardPorts: ports}))
	var ref *Refusal
	require.ErrorAs(t, Check(Settings{ForwardPorts: append(ports, 9999)}), &ref)
	assert.Equal(t, ReasonPublish, ref.Reason)
	assert.Equal(t, fieldFwd, ref.Field)
}

func TestHostSideRefusalNeverEchoesValues(t *testing.T) {
	t.Parallel()
	s := Settings{
		InitializeCommand: leakProbe,
		DockerComposeFile: leakProbe,
		Service:           leakProbe,
		BuildOptions:      []string{leakProbe},
		BuildCacheFrom:    []string{leakProbe},
		ContainerEnv:      map[string]string{dockerHost: leakProbe},
		RemoteEnv:         map[string]string{envHTTPSProxy: leakProbe},
		CapDrop:           []string{leakProbe},
		AppPort:           []any{leakProbe},
		ForwardPorts:      []any{leakProbe},
	}
	c := collector{}
	c.hostSide(s)
	require.Len(t, c.found, 10)
	for _, r := range c.found {
		assert.NotContains(t, r.Error(), leakProbe)
	}
}

func featureCase(name, id string, refused bool) checkCase {
	c := checkCase{name: name, s: Settings{Features: []string{id}}}
	if refused {
		c.reason, c.field = ReasonDockerInDocker, "features[0]"
	}
	return c
}

var featureCases = []checkCase{
	featureCase("podman-in-docker", "ghcr.io/acme/features/podman-in-docker:1", true),
	featureCase("kind-in-docker", "ghcr.io/acme/kind-in-docker", true),
	featureCase("digest only", "ghcr.io/acme/Docker-In-Docker@sha256:abc", true),
	featureCase("registry port and tag", "localhost:5000/x/docker-in-docker:2", true),
	featureCase("directory segment", "./docker-in-docker/feature", true),
	featureCase("backslash path", `.\features\dind`, true),
	featureCase("tarball url", "https://example.test/docker-in-docker.tgz", true),
	featureCase("outside of docker", "ghcr.io/acme/docker-outside-of-docker:1", true),
	featureCase("plain registry feature", "localhost:5000/acme/node:1", false),
	featureCase("digest pinned feature", "ghcr.io/acme/tool@sha256:abcdef", false),
	featureCase("unknown local path", "./local-tool", false),
	featureCase("docker named helper", "ghcr.io/acme/docker-compose-helper:1", false),
}

func TestFeatureIDs(t *testing.T) {
	t.Parallel()
	runCases(t, featureCases)
}
