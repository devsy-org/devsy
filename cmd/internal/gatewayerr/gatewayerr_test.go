package gatewayerr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/platformclient"
	"github.com/stretchr/testify/require"
)

func TestExplainAddsRetryAfterToRateLimits(t *testing.T) {
	apiErr := &platformclient.APIError{
		Status: http.StatusTooManyRequests, Message: "slow down", RetryAfter: 90 * time.Second,
	}

	err := Explain(fmt.Errorf("wrapped: %w", apiErr))

	require.ErrorContains(t, err, "slow down (retry after 90s)")
	var got *platformclient.APIError
	require.ErrorAs(t, err, &got)
}

func TestExplainWithoutAWaitSaysRetryLater(t *testing.T) {
	err := Explain(&platformclient.APIError{Status: http.StatusTooManyRequests})

	require.ErrorContains(t, err, "(retry later)")
}

func TestExplainLeavesOtherErrorsAlone(t *testing.T) {
	other := errors.New("boom")
	unauthorized := &platformclient.APIError{
		Status:     http.StatusUnauthorized,
		RetryAfter: time.Second,
	}

	require.Equal(t, other, Explain(other))
	require.Equal(t, error(unauthorized), Explain(unauthorized))
	require.NoError(t, Explain(nil))
}
