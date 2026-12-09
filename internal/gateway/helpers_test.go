package gateway

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// newTestKey returns a client key pair. The private half stays in memory.
func newTestKey(t testing.TB) (ssh.Signer, string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	line := string(ssh.MarshalAuthorizedKey(signer.PublicKey()))

	return signer, line
}

func testSpec(t testing.TB, uid string) (GrantSpec, ssh.Signer) {
	t.Helper()
	signer, line := newTestKey(t)

	return GrantSpec{
		Label:        "laptop",
		Context:      testContext,
		WorkspaceUID: uid,
		WorkspaceID:  "project",
		Identity:     Identity{User: testUser, UID: 1000, GID: 1000},
		PublicKey:    line,
	}, signer
}

func mustPolicy(t testing.TB) *Policy {
	t.Helper()
	p, err := NewPolicy()
	if err != nil {
		t.Fatal(err)
	}

	return p
}

const (
	testUser      = "dev"
	testRoot      = "root"
	testSFTP      = "sftp"
	testSleep     = "sleep"
	testUID1      = "uid-1"
	testUID2      = "uid-2"
	testOtherCtx  = "other"
	testContext   = "default"
	testWildAddr  = "0.0.0.0:3000"
	testLoopAddr  = "127.0.0.1:3000"
	testTermSig   = "TERM"
	testReserved  = "127.0.0.1:2222"
	testOSWindows = "windows"
	testTraversal = "../x"
)

var testNow = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func testSecond(i int) time.Duration { return time.Duration(i) * time.Second }

func weakRSAKey() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, 1024) //nolint:gosec // weak on purpose
}
