// Package gatewayerr turns gateway failures into messages for the terminal.
package gatewayerr

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/devsy-org/devsy/pkg/platformclient"
)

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
// gateway can echo the request, which holds a password or a token. Other errors
// are returned as they are.
func Explain(err error) error {
	var apiErr *platformclient.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	text := fmt.Sprintf("gateway returned status %d", apiErr.Status)
	if apiErr.Status == http.StatusTooManyRequests {
		text += retryText(apiErr)
	}
	return &explained{text: text, err: err}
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
