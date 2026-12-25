package compare

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/compare"
)

func OpenStore(globalFlags *flags.GlobalFlags) (compare.Store, error) {
	s, err := newSession(globalFlags)
	if err != nil {
		return compare.Store{}, err
	}
	return s.store, nil
}
