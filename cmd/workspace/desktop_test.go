package workspace

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDesktopURLUsesTheDesktopNameAndKeepsThePasswordInTheFragment(t *testing.T) {
	link, err := desktopURL("https://my-app.localhost:15080", "abc123XY")
	require.NoError(t, err)
	assert.Equal(t, "https://desktop.my-app.localhost:15080/#password=abc123XY", link)
}
