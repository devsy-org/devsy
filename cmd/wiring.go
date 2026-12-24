package cmd

import (
	"sync"

	"github.com/devsy-org/devsy/pkg/image"
	"github.com/devsy-org/devsy/pkg/image/cloudauth"
	"github.com/devsy-org/devsy/pkg/secrets"
	"github.com/devsy-org/devsy/pkg/secrets/sopsdecrypt"
)

var wireHostLibraries = sync.OnceFunc(func() {
	image.SetKeychainProvider(cloudauth.Keychain)
	secrets.SetSOPSDecryptor(secrets.SOPSDecryptor{
		Data: sopsdecrypt.Data,
		File: sopsdecrypt.File,
	})
})
