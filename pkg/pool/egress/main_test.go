//go:build !windows

package egress_test

import (
	"testing"

	"github.com/devsy-org/devsy/internal/shorttemp"
)

func TestMain(m *testing.M) {
	shorttemp.Run(m)
}
