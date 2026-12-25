package selfupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateFromCompressed(t *testing.T) {
	const old = "old binary"
	var whole bytes.Buffer
	writer := gzip.NewWriter(&whole)
	_, err := writer.Write([]byte("new binary"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	files := map[string][]byte{
		"/whole": whole.Bytes(),
		"/cut":   whole.Bytes()[:whole.Len()-4],
		"/plain": []byte("not compressed"),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)

	for path, want := range map[string]string{
		"/whole":   "new binary",
		"/cut":     old,
		"/plain":   old,
		"/missing": old,
	} {
		target := filepath.Join(t.TempDir(), "renamed-cli")
		require.NoError(t, os.WriteFile(target, []byte(old), 0o600))

		err := updateFromCompressed(context.Background(), server.URL+path, target)

		assert.Equal(t, want == old, err != nil, path)
		got, readErr := os.ReadFile(filepath.Clean(target))
		require.NoError(t, readErr)
		assert.Equal(t, want, string(got), path)
	}
}
