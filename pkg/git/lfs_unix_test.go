//go:build unix

package git

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRepoUsesLFSIgnoresAnUnreadableDirectoryAndKeepsWalking(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	dir := writeLFSTree(t, map[string]string{
		"a/" + gitAttributesFile: lfsTrackedAttributes,
		"b/" + gitAttributesFile: lfsTrackedAttributes,
	})
	locked := filepath.Join(dir, "a")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	// #nosec G302 -- a directory needs its search bit back so the temp dir can be removed
	t.Cleanup(func() { _ = os.Chmod(locked, 0o750) })

	if !repoUsesLFS(dir) {
		t.Error("an unreadable directory must not stop the walk or hide a later match")
	}
}

// A FIFO named .gitattributes blocks any read until a writer opens it, so a
// walk that kept going after the first match would hang on it.
func TestRepoUsesLFSStopsAtTheFirstMatch(t *testing.T) {
	dir := writeLFSTree(t, map[string]string{"a/" + gitAttributesFile: lfsTrackedAttributes})
	fifo := filepath.Join(dir, "b", gitAttributesFile)
	if err := os.MkdirAll(filepath.Dir(fifo), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("fifo unavailable: %v", err)
	}

	result := make(chan bool, 1)
	go func() { result <- repoUsesLFS(dir) }()
	select {
	case got := <-result:
		if !got {
			t.Error("repoUsesLFS = false, want true")
		}
	case <-time.After(5 * time.Second):
		// Opening a writer lets the stuck read see EOF and the goroutine exit.
		// #nosec G304 -- fifo is inside this test's temp dir
		if w, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
		t.Fatal("repoUsesLFS kept walking after the first match")
	}
}
