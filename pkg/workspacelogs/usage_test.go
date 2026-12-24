package workspacelogs

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStoreUsageIsSynchronizedBetweenCallers(t *testing.T) {
	s, err := Open(Options{Root: t.TempDir()})
	require.NoError(t, err)

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			assert.NoError(t, s.withStoreLock(true, func() error { return nil }))
		})
		time.Sleep(100 * time.Millisecond)
	}
	wg.Wait()
}
