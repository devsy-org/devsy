package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"

	"golang.org/x/crypto/ssh"
)

const maxHostKeyBytes = 8 << 10

// HostKeyInfo is the public half of the host key, shown to clients.
type HostKeyInfo struct {
	Line        string
	Fingerprint string
}

// HostKey returns the persistent Ed25519 gateway host key, creating it on
// first use. Replacing it is a separate, explicit operation.
func (s *Store) HostKey() (ssh.Signer, error) {
	signer, err := s.readHostKey()
	if err == nil {
		return signer, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	return s.createHostKey()
}

func (s *Store) readHostKey() (ssh.Signer, error) {
	data, err := readPrivateFile(s.path(hostKeyFileName), maxHostKeyBytes)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("parse gateway host key: %w", err)
	}
	if signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
		return nil, errors.New("gateway host key is not Ed25519")
	}

	return signer, nil
}

func (s *Store) createHostKey() (ssh.Signer, error) {
	unlock, err := s.Lock(context.Background())
	if err != nil {
		return nil, err
	}
	defer unlock()
	// Another process may have created it while this one waited.
	signer, err := s.readHostKey()
	if err == nil {
		return signer, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		// A transient read error must not replace a key clients have pinned.
		return nil, err
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate host key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "devsy gateway host key")
	if err != nil {
		return nil, fmt.Errorf("encode host key: %w", err)
	}
	if err := s.writePrivate(hostKeyFileName, pem.EncodeToMemory(block)); err != nil {
		return nil, err
	}

	return ssh.NewSignerFromKey(priv)
}

// ExistingHostKeyInfo reports the host key without creating one. It returns a
// zero value when no key exists yet, so a read-only status never mints a key.
func (s *Store) ExistingHostKeyInfo() (HostKeyInfo, error) {
	signer, err := s.readHostKey()
	if errors.Is(err, os.ErrNotExist) {
		return HostKeyInfo{}, nil
	}
	if err != nil {
		return HostKeyInfo{}, err
	}

	return hostKeyInfo(signer), nil
}

// HostKeyInfo returns the host key line for a known-hosts file and its
// SHA256 fingerprint. It never includes private material.
func (s *Store) HostKeyInfo() (HostKeyInfo, error) {
	signer, err := s.HostKey()
	if err != nil {
		return HostKeyInfo{}, err
	}

	return hostKeyInfo(signer), nil
}

func hostKeyInfo(signer ssh.Signer) HostKeyInfo {
	pub := signer.PublicKey()

	return HostKeyInfo{
		Line:        pub.Type() + " " + base64.StdEncoding.EncodeToString(pub.Marshal()),
		Fingerprint: ssh.FingerprintSHA256(pub),
	}
}
