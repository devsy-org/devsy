package telemetry

import "testing"

func TestPublicProviderName(t *testing.T) {
	for name, want := range map[string]string{
		"":                "",
		"podman":          "podman",
		"aws":             "aws",
		"acme-prod-host":  customProviderName,
		"/home/me/custom": customProviderName,
	} {
		if got := publicProviderName(name); got != want {
			t.Errorf("publicProviderName(%q) = %q, want %q", name, got, want)
		}
	}
}
