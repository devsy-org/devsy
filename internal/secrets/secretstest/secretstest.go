package secretstest

import (
	"errors"
	"testing"

	"github.com/devsy-org/devsy/internal/secrets/internal/scryptcost"
	keyring "github.com/zalando/go-keyring"
)

const WorkFactor = 10

func Run(m *testing.M) int {
	keyring.MockInitWithError(errors.New("the OS keychain is off in tests"))
	defer scryptcost.Set(WorkFactor)()
	return m.Run()
}
