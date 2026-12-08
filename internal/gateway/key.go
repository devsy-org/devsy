package gateway

import (
	"bytes"
	"crypto/rsa"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	// MaxPublicKeyFileBytes bounds a public key file read from disk.
	MaxPublicKeyFileBytes = 16 << 10

	minRSABits = 2048
)

// ErrPrivateKey is returned when key input looks like private key material.
var ErrPrivateKey = errors.New("input contains a private key, supply the public key instead")

// ParsedKey is a validated client public key.
type ParsedKey struct {
	Key         ssh.PublicKey
	Line        string
	Fingerprint string
}

// ReadPublicKey reads one public key from r with a size limit. It rejects
// private keys, several keys, certificates and authorized_keys options.
func ReadPublicKey(r io.Reader) (ParsedKey, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxPublicKeyFileBytes+1))
	if err != nil {
		return ParsedKey{}, fmt.Errorf("read public key: %w", err)
	}
	if len(data) > MaxPublicKeyFileBytes {
		return ParsedKey{}, fmt.Errorf("public key file exceeds %d bytes", MaxPublicKeyFileBytes)
	}

	return ParsePublicKey(string(data))
}

// ParsePublicKey validates one authorized_keys style public key line.
func ParsePublicKey(text string) (ParsedKey, error) {
	if bytes.Contains([]byte(text), []byte("PRIVATE KEY")) {
		return ParsedKey{}, ErrPrivateKey
	}
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(text))
	if err != nil {
		return ParsedKey{}, fmt.Errorf("malformed public key: %w", err)
	}
	if len(options) > 0 {
		return ParsedKey{}, errors.New("authorized_keys options are not supported")
	}
	if hasContent(rest) {
		return ParsedKey{}, errors.New("expected exactly one public key")
	}
	if err := checkKeyType(key); err != nil {
		return ParsedKey{}, err
	}

	return ParsedKey{
		Key:         key,
		Line:        strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))),
		Fingerprint: ssh.FingerprintSHA256(key),
	}, nil
}

func hasContent(rest []byte) bool {
	for line := range strings.SplitSeq(string(rest), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return true
		}
	}

	return false
}

func checkKeyType(key ssh.PublicKey) error {
	switch key.Type() {
	case ssh.KeyAlgoED25519,
		ssh.KeyAlgoECDSA256,
		ssh.KeyAlgoECDSA384,
		ssh.KeyAlgoECDSA521:
		return nil
	case ssh.KeyAlgoRSA:
		return checkRSASize(key)
	default:
		return fmt.Errorf("unsupported public key type %q", key.Type())
	}
}

func checkRSASize(key ssh.PublicKey) error {
	cpk, ok := key.(ssh.CryptoPublicKey)
	if !ok {
		return errors.New("cannot inspect RSA key")
	}
	pub, ok := cpk.CryptoPublicKey().(*rsa.PublicKey)
	if !ok || pub.N.BitLen() < minRSABits {
		return fmt.Errorf("RSA keys need at least %d bits", minRSABits)
	}

	return nil
}

// ParseStoredKey parses a key already stored in a policy and checks that its
// recorded fingerprint matches.
func ParseStoredKey(line, fingerprint string) (ssh.PublicKey, error) {
	parsed, err := ParsePublicKey(line)
	if err != nil {
		return nil, err
	}
	if parsed.Fingerprint != fingerprint {
		return nil, errors.New("stored fingerprint does not match the public key")
	}

	return parsed.Key, nil
}

// KeysEqual compares two public keys in constant time.
func KeysEqual(a, b ssh.PublicKey) bool {
	return subtle.ConstantTimeCompare(a.Marshal(), b.Marshal()) == 1
}
