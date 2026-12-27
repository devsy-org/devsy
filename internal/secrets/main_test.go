package secrets

import (
	"errors"
	"os"
	"testing"

	"github.com/devsy-org/devsy/internal/secrets/sopsdecrypt"
	keyring "github.com/zalando/go-keyring"
)

func TestMain(m *testing.M) {
	SetSOPSDecryptor(SOPSDecryptor{Data: sopsdecrypt.Data, File: sopsdecrypt.File})
	keyring.MockInitWithError(errors.New("the OS keychain is off in tests"))
	os.Exit(m.Run())
}
