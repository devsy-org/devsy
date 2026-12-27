//go:build windows

package docker

import (
	"fmt"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

type lease struct{}

func acquireLease(string) (*lease, error) {
	return nil, fmt.Errorf("lease egress socket directory: %w", provider.ErrEgressUnsupported)
}

func probeLease(dir string) (*lease, error) { return acquireLease(dir) }

func (*lease) release() {}
