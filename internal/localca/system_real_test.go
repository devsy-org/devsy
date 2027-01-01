package localca

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const realTrustVariable = "DEVSY_TEST_SYSTEM_TRUST"

func TestTheSystemTrustsAndForgetsForReal(t *testing.T) {
	if os.Getenv(realTrustVariable) != "true" {
		t.Skip("changes the trust store of this user; set " + realTrustVariable + "=true")
	}
	if runtime.GOOS != osDarwin && runtime.GOOS != osWindows {
		t.Skip("the system verifier does not read the browser databases")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	store := Store{Dir: t.TempDir()}
	authority, err := store.Ensure()
	require.NoError(t, err)
	system, err := CurrentSystem()
	require.NoError(t, err)
	allowed, err := authority.Issue(domain)
	require.NoError(t, err)
	outside, err := authority.Issue("example.com")
	require.NoError(t, err)
	require.Error(t, systemVerify(allowed, domain))

	_, err = system.Install(ctx, authority)
	require.NoError(t, err)
	t.Cleanup(func() { _ = system.Uninstall(context.Background(), authority) })
	require.NoError(t, systemVerify(allowed, domain))
	require.NoError(t, systemVerify(allowed, "3000."+domain))
	require.Error(t, systemVerify(outside, "example.com"))

	require.NoError(t, system.Uninstall(ctx, authority))
	require.Error(t, systemVerify(allowed, domain))
}

func systemVerify(cert *tls.Certificate, name string) error {
	_, err := cert.Leaf.Verify(x509.VerifyOptions{DNSName: name})
	return err
}
