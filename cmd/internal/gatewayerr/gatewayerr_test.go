package gatewayerr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/platformclient"
	"github.com/stretchr/testify/require"
)

func TestExplainShowsTheStatusAndRetryAfterOfRateLimits(t *testing.T) {
	apiErr := &platformclient.APIError{
		Status: http.StatusTooManyRequests, Message: "slow down", RetryAfter: 90 * time.Second,
	}

	err := Explain(fmt.Errorf("wrapped: %w", apiErr))

	require.EqualError(t, err, "gateway returned status 429 (retry after 90s)")
	var got *platformclient.APIError
	require.ErrorAs(t, err, &got)
}

func TestExplainWithoutAWaitSaysRetryLater(t *testing.T) {
	err := Explain(&platformclient.APIError{Status: http.StatusTooManyRequests})

	require.EqualError(t, err, "gateway returned status 429 (retry later)")
}

func TestExplainNeverRepeatsTextFromTheGateway(t *testing.T) {
	const echoed = "echoed-secret-3c9d"
	for _, status := range []int{
		http.StatusBadRequest, http.StatusUnauthorized, http.StatusTooManyRequests,
		http.StatusInternalServerError,
	} {
		err := Explain(&platformclient.APIError{
			Status: status, Code: echoed, Message: "bad request " + echoed,
		})

		require.NotContains(t, err.Error(), echoed, status)
		require.ErrorContains(t, err, fmt.Sprintf("status %d", status))
	}
}

func TestExplainKeepsTheUnauthorizedClassification(t *testing.T) {
	err := Explain(&platformclient.APIError{Status: http.StatusUnauthorized})

	require.True(t, platformclient.IsUnauthorized(err))
}

func TestExplainLeavesOtherErrorsAlone(t *testing.T) {
	other := errors.New("boom")

	require.Equal(t, other, Explain(other))
	require.NoError(t, Explain(nil))
}
