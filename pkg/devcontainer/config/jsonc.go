package config

import (
	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
	"github.com/tailscale/hujson"
)

// standardizeJSONC converts JSONC to JSON. hujson recurses once per nesting
// level, so input deeper than the limit is refused first: a hostile file would
// otherwise overflow the stack and kill the process.
func standardizeJSONC(data []byte) ([]byte, error) {
	if err := jsoncdepth.Check(data, jsoncdepth.DefaultMaxDepth); err != nil {
		return nil, err
	}
	return hujson.Standardize(data)
}
