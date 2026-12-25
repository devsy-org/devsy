package vscode

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildOpenArgsEncodesCommandCharacters(t *testing.T) {
	folder := `/workspaces/a&b|c<d>e^f(g)!h"i j`
	args := buildOpenArgs("ws.devsy", folder, false, false)
	uri := args[len(args)-1]

	assert.NotRegexp(t, `[&|<>^()!" ]`, uri)
	parsed, err := url.Parse(uri)
	require.NoError(t, err)
	assert.Equal(t, folder, parsed.Path)
}
