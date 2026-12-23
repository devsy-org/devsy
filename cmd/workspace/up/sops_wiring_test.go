package up

import (
	"github.com/devsy-org/devsy/pkg/secrets"
	"github.com/devsy-org/devsy/pkg/secrets/sopsdecrypt"
)

func init() {
	secrets.SetSOPSDecryptor(secrets.SOPSDecryptor{Data: sopsdecrypt.Data, File: sopsdecrypt.File})
}
