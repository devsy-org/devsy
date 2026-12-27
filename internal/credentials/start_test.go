package credentials

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartCredentialsServerIsReachableOnReturn(t *testing.T) {
	port, err := StartCredentialsServer(t.Context(), &mockCredentialsClient{})
	require.NoError(t, err)

	owner, err := FetchOwner(t.Context(), port)
	require.NoError(t, err)
	assert.Empty(t, owner)
}
