package sopsdecrypt

import "github.com/getsops/sops/v3/decrypt"

func Data(encrypted []byte, format string) ([]byte, error) {
	return decrypt.Data(encrypted, format)
}

func File(path, format string) ([]byte, error) {
	return decrypt.File(path, format)
}
