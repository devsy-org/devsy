package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckExtendsContained(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "host.json")
	require.NoError(t, os.WriteFile(outside, []byte(`{}`), 0o600))
	const name = "devcontainer.json"

	for label, tc := range map[string]struct {
		config  string
		refused bool
	}{
		"no extends":    {config: `{"image":"a"}`},
		"inside":        {config: `{"extends":"./base.json"}`},
		"parent escape": {config: `{"extends":"../../host.json"}`, refused: true},
		"absolute":      {config: `{"extends":"` + filepath.ToSlash(outside) + `"}`, refused: true},
		"variable":      {config: `{"extends":"${localEnv:HOME}/x.json"}`, refused: true},
		"registry":      {config: `{"extends":"ghcr.io/org/config:1"}`, refused: true},
		"linked parent": {config: `{"extends":"./link.json"}`, refused: true},
		"nested escape": {config: `{"extends":"./nested.json"}`, refused: true},
	} {
		t.Run(label, func(t *testing.T) {
			root := t.TempDir()
			write := func(file, content string) {
				require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(content), 0o600))
			}
			write(name, tc.config)
			write("base.json", `{}`)
			write("nested.json", `{"extends":"../host.json"}`)
			require.NoError(t, os.Symlink(outside, filepath.Join(root, "link.json")))

			err := CheckExtendsContained(root, name)

			if tc.refused {
				assert.ErrorIs(t, err, ErrExtendsOutside)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
