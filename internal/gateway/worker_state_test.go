package gateway

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/stretchr/testify/require"
)

func newWorkerStateStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "gw"))
	require.NoError(t, err)

	return store
}

// The launching CLI and the worker both rewrite worker.json. A worker publish
// that read the state before the launch saved its process reference must not
// write the stale copy back over it.
func TestSaveLaunchAndWorkerPublishKeepProcessReference(t *testing.T) {
	ref := command.ProcessRef{PID: 4242, Identity: "worker"}
	for range 50 {
		store := newWorkerStateStore(t)
		ctl := &Controller{Store: store}
		w := &Worker{
			store:    store,
			policy:   &Policy{Gateway: Settings{ID: "gw"}},
			launchID: "launch",
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = ctl.saveLaunch("gw", "launch", ref)
		}()
		go func() {
			defer wg.Done()
			w.mu.Lock()
			w.publishLocked(WorkerListening)
			w.mu.Unlock()
		}()
		wg.Wait()

		st, err := store.LoadWorker()
		require.NoError(t, err)
		require.NotNil(t, st)
		require.Equal(t, ref, st.Process)
	}
}

func TestSaveLaunchReturnsWorkerStateReadError(t *testing.T) {
	store := newWorkerStateStore(t)
	path := filepath.Join(store.Dir(), workerFileName)
	require.NoError(t, os.WriteFile(path, []byte("{not json"), fileMode))
	ctl := &Controller{Store: store}

	err := ctl.saveLaunch("gw", "launch", command.ProcessRef{PID: 1})

	require.Error(t, err)
	data, readErr := readPrivateFile(path, maxWorkerStateBytes)
	require.NoError(t, readErr)
	require.Equal(t, "{not json", string(data), "an unreadable state must not be replaced")
}

func TestWorkerPublishKeepsUnreadableState(t *testing.T) {
	store := newWorkerStateStore(t)
	path := filepath.Join(store.Dir(), workerFileName)
	require.NoError(t, os.WriteFile(path, []byte("{not json"), fileMode))
	w := &Worker{store: store, policy: &Policy{Gateway: Settings{ID: "gw"}}}

	w.mu.Lock()
	w.publishLocked(WorkerListening)
	w.mu.Unlock()

	data, err := readPrivateFile(path, maxWorkerStateBytes)
	require.NoError(t, err)
	require.Equal(t, "{not json", string(data))
}
