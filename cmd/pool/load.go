package pool

import (
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

const codeInvalidPoolConfig clierr.Code = "invalid_pool_config"

func loadPool(path string) (*poolconfig.Pool, error) {
	pool, err := poolconfig.Load(path)
	if err != nil {
		return nil, &clierr.CLIError{
			Code: codeInvalidPoolConfig, Message: err.Error(),
			Hint: "Fix the pool file and check it with `devsy pool validate -f <file>`.",
		}
	}
	return pool, nil
}
