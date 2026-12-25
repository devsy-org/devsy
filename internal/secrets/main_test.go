package secrets

import (
	"os"
	"testing"

	"github.com/devsy-org/devsy/internal/secrets/sopsdecrypt"
)

func TestMain(m *testing.M) {
	SetSOPSDecryptor(SOPSDecryptor{Data: sopsdecrypt.Data, File: sopsdecrypt.File})
	os.Exit(m.Run())
}
