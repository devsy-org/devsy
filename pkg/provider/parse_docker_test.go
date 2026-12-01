package provider

import (
	"strings"
	"testing"
)

const (
	enabledDockerPolicy  = "true"
	disabledDockerPolicy = "false"
)

const templatePolicyCase = "template"

func TestParseDockerConfigureDaemon(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "unset"},
		{name: "enabled", value: enabledDockerPolicy},
		{name: "disabled", value: disabledDockerPolicy},
		{name: templatePolicyCase, value: "${CONFIGURE_DAEMON}"},
		{name: "bare template", value: "$CONFIGURE_DAEMON"},
		{name: "invalid", value: "sometimes", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertDockerDaemonValueForTest(t, tc.value, tc.wantErr)
		})
	}
}

func dockerDaemonManifestForTest(t *testing.T, value string) string {
	t.Helper()
	manifest := "name: docker-policy\nagent:\n  driver: docker\n"
	if value != "" {
		manifest += "  docker:\n    configureDaemon: " + value + "\n"
	}
	return manifest + "exec:\n  command: echo hi\n"
}

func assertDockerDaemonPolicyErrorForTest(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "agent.docker.configureDaemon") {
		t.Fatalf("ParseProvider() error = %v, want Docker daemon policy error", err)
	}
}

func assertDockerDaemonValueForTest(t *testing.T, value string, wantErr bool) {
	t.Helper()
	parsed, err := ParseProvider(strings.NewReader(dockerDaemonManifestForTest(t, value)))
	if wantErr {
		assertDockerDaemonPolicyErrorForTest(t, err)
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if string(parsed.Agent.Docker.ConfigureDaemon) != value {
		t.Errorf("ConfigureDaemon = %q, want %q", parsed.Agent.Docker.ConfigureDaemon, value)
	}
}

func TestParseDockerInstallPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "disabled", value: disabledDockerPolicy},
		{name: "enabled", value: enabledDockerPolicy},
		{name: templatePolicyCase, value: "${INSTALL_DOCKER}"},
		{name: "invalid", value: "sometimes", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := "name: docker-policy\nagent:\n  driver: docker\n  docker:\n    install: " +
				tc.value + "\nexec:\n  command: echo hi\n"
			parsed, err := ParseProvider(strings.NewReader(manifest))
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "agent.docker.install") {
					t.Fatalf("ParseProvider() error = %v, want Docker install policy error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(parsed.Agent.Docker.Install) != tc.value {
				t.Errorf("Install = %q, want %q", parsed.Agent.Docker.Install, tc.value)
			}
		})
	}
}
