// Package gatewayerr turns gateway failures into messages for the terminal.
package gatewayerr

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/devsy-org/devsy/pkg/platformclient"
)

// Explain adds the wait the gateway asked for to a 429. Any other error is
// returned as it is. The result still matches errors.As for *APIError.
func Explain(err error) error {
	var apiErr *platformclient.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
		return err
	}
	if apiErr.RetryAfter <= 0 {
		return fmt.Errorf("%w (retry later)", err)
	}
	return fmt.Errorf("%w (retry after %ds)", err, int(apiErr.RetryAfter.Seconds()))
}
