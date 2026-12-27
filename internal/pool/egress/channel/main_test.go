//go:build !windows

package channel

import (
	"testing"

	"github.com/devsy-org/devsy/internal/shorttemp"
)

func TestMain(m *testing.M) {
	shorttemp.Run(m)
}
