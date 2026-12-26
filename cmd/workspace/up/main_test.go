package up

import (
	"os"
	"testing"

	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/internal/secrets/secretstest"
	"github.com/devsy-org/devsy/internal/secrets/sopsdecrypt"
)

func TestMain(m *testing.M) {
	secrets.SetSOPSDecryptor(secrets.SOPSDecryptor{Data: sopsdecrypt.Data, File: sopsdecrypt.File})
	os.Exit(secretstest.Run(m))
}
