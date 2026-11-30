package gatewayerr

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/platformclient"
	"github.com/devsy-org/devsy/pkg/platformclient/tlstest"
	"github.com/stretchr/testify/require"
)

const certificateSubject = "canary-subject-7f3a"

func TestExplainReportsEveryCertificateProblemWithFixedText(t *testing.T) {
	now := time.Now()
	cases := map[string]struct {
		opts tlstest.Options
		// cause checks that the fixture failed for the reason its name gives.
		cause func(error) bool
	}{
		"unknown authority": {
			opts: tlstest.Options{
				Subject: certificateSubject, NotBefore: now.Add(-time.Hour),
				NotAfter: now.Add(time.Hour),
			},
			cause: func(err error) bool {
				var target x509.UnknownAuthorityError
				return errors.As(err, &target)
			},
		},
		"wrong host": {
			opts: tlstest.Options{
				Subject: certificateSubject, DNSNames: []string{"canary-host.example"},
				OmitLoopbackIP: true, NotBefore: now.Add(-time.Hour),
				NotAfter: now.Add(time.Hour), Trusted: true,
			},
			cause: func(err error) bool {
				var target x509.HostnameError
				return errors.As(err, &target)
			},
		},
		"expired": {
			opts: tlstest.Options{
				Subject: certificateSubject, NotBefore: now.Add(-48 * time.Hour),
				NotAfter: now.Add(-24 * time.Hour), Trusted: true,
			},
			cause: invalidBecause(x509.Expired),
		},
		"not yet valid": {
			opts: tlstest.Options{
				Subject: certificateSubject, NotBefore: now.Add(24 * time.Hour),
				NotAfter: now.Add(48 * time.Hour), Trusted: true,
			},
			cause: invalidBecause(x509.Expired),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			server, client := tlstest.NewServer(t, http.NotFoundHandler(), tc.opts)
			err := platformclient.New(server.URL, client).Logout(context.Background(), "token")
			require.Error(t, err)
			require.True(t, tc.cause(err), "unexpected cause: %T", errors.Unwrap(err))

			got := Explain(err)

			require.EqualError(t, got, certificateText)
			require.NotContains(t, got.Error(), certificateSubject)
			require.NotContains(t, got.Error(), "canary-host")
			require.NotContains(t, got.Error(), "x509")
		})
	}
}

func invalidBecause(reason x509.InvalidReason) func(error) bool {
	return func(err error) bool {
		var target x509.CertificateInvalidError
		return errors.As(err, &target) && target.Reason == reason
	}
}

func TestExplainKeepsNetworkErrorsAsTheyAre(t *testing.T) {
	server, client := tlstest.NewServer(t, http.NotFoundHandler(), tlstest.Options{
		Subject: certificateSubject, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), Trusted: true,
	})
	server.Close()
	err := platformclient.New(server.URL, client).Logout(context.Background(), "token")
	require.Error(t, err)

	got := Explain(err)

	require.Equal(t, err, got)
	require.EqualError(t, got, "calling gateway: could not reach the gateway")
}
