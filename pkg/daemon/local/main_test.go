//go:build !windows

package local

import (
	"testing"

	"github.com/devsy-org/devsy/internal/shorttemp"
)

func TestMain(m *testing.M) {
	shorttemp.Run(m)
}
