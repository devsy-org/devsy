// Package gatewayerr turns gateway failures into messages for the terminal.
package gatewayerr

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"

	"github.com/devsy-org/devsy/internal/platformclient"
)

// certificateText replaces every certificate failure. The underlying error
// holds the certificate subject, issuer and names, so none of it is printed.
const certificateText = "gateway certificate is not trusted\n" +
	"Check the gateway URL and the system trust store."

// explained carries a fixed message and keeps the gateway error underneath, so
// errors.As and platformclient.IsUnauthorized still work on it.
type explained struct {
	text string
	err  error
}

func (e *explained) Error() string { return e.text }

func (e *explained) Unwrap() error { return e.err }

// Explain describes a gateway error response by its status and, for a 429, the
// wait the gateway asked for. It never repeats text the gateway sent, because a
// gateway can echo the request, which holds a password or a token. A failed
// certificate check gets one fixed text. Other errors are returned as they are.
func Explain(err error) error {
	var apiErr *platformclient.APIError
	if !errors.As(err, &apiErr) {
		if isCertificateError(err) {
			return &explained{text: certificateText, err: err}
		}
		return err
	}
	text := fmt.Sprintf("gateway returned status %d", apiErr.Status)
	if apiErr.Status == http.StatusTooManyRequests {
		text += retryText(apiErr)
	}
	return &explained{text: text, err: err}
}

// isCertificateError reports a failed certificate check by the typed errors of
// crypto/tls and crypto/x509, never by their text.
func isCertificateError(err error) bool {
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	return errors.As(err, &verify) || errors.As(err, &unknown) ||
		errors.As(err, &invalid) || errors.As(err, &host)
}

func retryText(apiErr *platformclient.APIError) string {
	switch {
	case apiErr.RetryAfterSeconds != "":
		return fmt.Sprintf(" (retry after %ss)", apiErr.RetryAfterSeconds)
	case apiErr.RetryAfter > 0:
		return fmt.Sprintf(" (retry after %ds)", int(apiErr.RetryAfter.Seconds()))
	default:
		return " (retry later)"
	}
}
