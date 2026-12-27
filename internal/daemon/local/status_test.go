package local

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleStatusRequiresName(t *testing.T) {
	rec := httptest.NewRecorder()

	(&Daemon{}).handleStatus(rec, httptest.NewRequest(http.MethodGet, "/status", http.NoBody))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestStampChangesWhenTheBinaryIsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devsy")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
	started := stampOf(path)
	assert.Equal(t, started, stampOf(path))

	require.NoError(t, os.WriteFile(path, []byte("newer"), 0o600))

	assert.NotEqual(t, started, stampOf(path))
}
