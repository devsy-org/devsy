package context

import (
	"os"
	"testing"

	"github.com/devsy-org/devsy/internal/secrets/secretstest"
)

func TestMain(m *testing.M) {
	os.Exit(secretstest.Run(m))
}
