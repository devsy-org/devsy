package oskeyring

import (
	"errors"

	keyring "github.com/zalando/go-keyring"
)

var ErrNoDefaultKeychain = errors.New("no default keychain is available")

func Set(service, user, value string) error {
	if !writable() {
		return ErrNoDefaultKeychain
	}

	return keyring.Set(service, user, value)
}
