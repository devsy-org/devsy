package image

import (
	"context"

	"github.com/google/go-containerregistry/pkg/authn"
)

type KeychainProvider func(context.Context) (authn.Keychain, error)

var keychainProvider KeychainProvider = func(context.Context) (authn.Keychain, error) {
	return authn.DefaultKeychain, nil
}

func SetKeychainProvider(provider KeychainProvider) {
	keychainProvider = provider
}

func GetKeychain(ctx context.Context) (authn.Keychain, error) {
	return keychainProvider(ctx)
}
