package cmd

import (
	"sync"

	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/internal/image/cloudauth"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/internal/secrets/sopsdecrypt"
)

var wireHostLibraries = sync.OnceFunc(func() {
	image.SetKeychainProvider(cloudauth.Keychain)
	secrets.SetSOPSDecryptor(secrets.SOPSDecryptor{
		Data: sopsdecrypt.Data,
		File: sopsdecrypt.File,
	})
})
