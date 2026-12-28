package open

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenReportsBrowserLaunchFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	launchErr := errors.New("no browser configured")
	err := openWithRetry(ctx, server.URL, func(string) error {
		cancel()
		return launchErr
	})
	require.ErrorIs(t, err, launchErr)
}
