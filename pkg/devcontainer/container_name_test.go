package devcontainer

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
)

func TestDefaultContainerName(t *testing.T) {
	for _, tc := range []struct {
		name     string
		runnerID string
		want     string
	}{
		{name: "workspace UID", runnerID: "my-app-8cb-513ab", want: "devsy-my-app-8cb-513ab"},
		{name: "legacy workspace ID", runnerID: "my-app", want: "devsy-my-app"},
		{name: "normalize", runnerID: "  My App_v2!  ", want: "devsy--my-app-v2-"},
		{name: "leading dash", runnerID: "-app", want: "devsy--app"},
		{name: "trailing dash", runnerID: "app-", want: "devsy-app-"},
		{name: "numeric", runnerID: "42", want: "devsy-42"},
		{name: "empty"},
		{name: "no usable characters", runnerID: "!?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, defaultContainerName(tc.runnerID))
		})
	}

	first := strings.Repeat("a", 80)
	second := first + "b"
	assert.Len(t, defaultContainerName(first), 63)
	assert.NotEqual(t, defaultContainerName(first), defaultContainerName(second))
}

func TestIdentityContainerName(t *testing.T) {
	const locationLabel = "location=a=b"
	first := []string{projectOneLabel, locationLabel}
	firstName := identityContainerName("app", first)
	assert.Equal(
		t,
		firstName,
		identityContainerName("app", []string{locationLabel, projectOneLabel}),
	)
	assert.NotEqual(
		t,
		firstName,
		identityContainerName("app", []string{"project=two", locationLabel}),
	)
	assert.NotEqual(t, firstName, identityContainerName("other", first))
	assert.NotEqual(t, firstName, identityContainerName("APP", first))
	assert.Equal(
		t,
		identityContainerName("app", nil),
		identityContainerName("app", config.GetDockerLabelForID("app")),
	)
	assert.NotEqual(t, identityContainerName("app", nil), identityContainerName("app-", nil))
	assert.Len(t, identityContainerName(strings.Repeat("a", 80), first), 63)
}
