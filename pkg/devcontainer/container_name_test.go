package devcontainer

import (
	"strings"
	"testing"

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
		{name: "normalize", runnerID: "  My App_v2!  ", want: "devsy-my-app-v2"},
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
