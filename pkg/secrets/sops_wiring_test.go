package secrets

import "github.com/devsy-org/devsy/pkg/secrets/sopsdecrypt"

func init() {
	SetSOPSDecryptor(SOPSDecryptor{Data: sopsdecrypt.Data, File: sopsdecrypt.File})
}
