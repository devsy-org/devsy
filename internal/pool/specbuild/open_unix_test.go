//go:build unix

package specbuild

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLoaderRefusesFIFOWithoutBlocking(t *testing.T) {
	root := loaderRoot(t)
	const name = "devcontainer.json"
	require.NoError(t, syscall.Mkfifo(filepath.Join(root, name), 0o600))
	result := make(chan error, 1)
	go func() {
		_, err := load(root, name)
		result <- err
	}()
	select {
	case err := <-result:
		require.Equal(t, refused(fieldDevcontainerPath), err)
	case <-time.After(2 * time.Second):
		t.Fatal("opening a FIFO blocked the loader")
	}
	writeDocument(t, root, "regular.json", `{}`)
	_, err := load(root, "regular.json")
	require.NoError(t, err)
}
