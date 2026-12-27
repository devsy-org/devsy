package template

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTemplateArgsMustMatchEnum(t *testing.T) {
	metadata := &TemplateMetadata{Options: map[string]TemplateOption{
		"variant": {Enum: []any{"bookworm", "bullseye"}, Default: "bookworm"},
		"name":    {},
	}}

	require.NoError(t, validateTemplateArgs(parseTemplateArgs(nil, metadata), metadata))
	require.NoError(t, validateTemplateArgs(
		parseTemplateArgs([]string{"variant=bullseye", "name=anything"}, metadata), metadata,
	))

	err := validateTemplateArgs(parseTemplateArgs([]string{"variant=typo"}, metadata), metadata)
	assert.EqualError(
		t, err, `template option "variant" does not accept "typo", use one of: bookworm, bullseye`,
	)
}
