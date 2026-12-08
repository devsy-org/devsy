package gateway

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGuestErrorWithoutCauseFallsBackToMessage(t *testing.T) {
	err := &GuestError{Message: "the agent is too old"}

	require.NotPanics(t, func() { _ = err.Error() })
	require.Equal(t, "the agent is too old", err.Error())
	require.NoError(t, errors.Unwrap(err))
}

func TestGuestErrorWithCauseReportsTheCause(t *testing.T) {
	cause := errors.New("backend down")
	err := &GuestError{Message: "try later", Err: cause}

	require.Equal(t, "backend down", err.Error())
	require.ErrorIs(t, err, cause)
}
