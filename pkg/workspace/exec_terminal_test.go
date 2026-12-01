package workspace

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

func TestForwardExecWindowChangesUsesCurrentDimensions(t *testing.T) {
	ctx := context.Background()
	windowChanges := make(chan os.Signal, 2)
	windowSizes := [][2]int{{100, 35}, {132, 44}}
	var sizeIndex int
	gotChanges := make(chan [2]int, len(windowSizes))
	stop := forwardExecWindowChanges(
		ctx,
		windowChanges,
		func() (int, int, error) {
			size := windowSizes[sizeIndex]
			sizeIndex++
			return size[0], size[1], nil
		},
		func(height, width int) error {
			gotChanges <- [2]int{height, width}
			return nil
		},
	)

	windowChanges <- os.Interrupt
	if got := receiveWindowChange(t, gotChanges); got != [2]int{35, 100} {
		t.Fatalf("first window change = %v, want height 35, width 100", got)
	}
	windowChanges <- os.Interrupt
	if got := receiveWindowChange(t, gotChanges); got != [2]int{44, 132} {
		t.Fatalf("second window change = %v, want height 44, width 132", got)
	}

	stop()
	stop()
	windowChanges <- os.Interrupt
	select {
	case got := <-gotChanges:
		t.Fatalf("forwarder sent a resize after cleanup: %v", got)
	default:
	}
}

func TestExecWindowSizeWatcherStopsAndJoins(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, stop := newExecWindowSizeWatcher(ctx)

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("window-size watcher did not stop")
	}
}

func TestForwardExecWindowChangesStopsOnParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	windowChanges := make(chan os.Signal, 1)
	var sends int
	stop := forwardExecWindowChanges(
		ctx,
		windowChanges,
		func() (int, int, error) { return 90, 30, nil },
		func(int, int) error {
			sends++
			return nil
		},
	)

	cancel()
	windowChanges <- os.Interrupt
	stop()
	if sends != 0 {
		t.Fatalf("forwarder sent %d resize after parent cancellation, want 0", sends)
	}
}

func TestForwardExecWindowChangesSkipsFailedSizeLookup(t *testing.T) {
	windowChanges := make(chan os.Signal, 2)
	sizes := []struct {
		width, height int
		err           error
	}{{0, 0, errors.New("size unavailable")}, {120, 40, nil}}
	var sizeIndex int
	gotChanges := make(chan [2]int, len(sizes))
	stop := forwardExecWindowChanges(
		t.Context(),
		windowChanges,
		func() (int, int, error) {
			size := sizes[sizeIndex]
			sizeIndex++
			return size.width, size.height, size.err
		},
		func(height, width int) error {
			gotChanges <- [2]int{height, width}
			return nil
		},
	)

	windowChanges <- os.Interrupt
	windowChanges <- os.Interrupt
	if got := receiveWindowChange(t, gotChanges); got != [2]int{40, 120} {
		t.Fatalf("window change after a failed lookup = %v, want height 40, width 120", got)
	}
	stop()
	if len(gotChanges) != 0 {
		t.Fatalf("forwarder sent %d extra resizes, want 0", len(gotChanges))
	}
}

func TestForwardExecWindowChangesStopsWhenChannelCloses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		windowChanges := make(chan os.Signal, 1)
		var sizeCalls int
		sent := make(chan struct{}, 1)
		stop := forwardExecWindowChanges(
			context.Background(),
			windowChanges,
			func() (int, int, error) {
				sizeCalls++
				return 90, 30, nil
			},
			func(int, int) error {
				sent <- struct{}{}
				return nil
			},
		)

		windowChanges <- os.Interrupt
		synctest.Wait()
		close(windowChanges)
		synctest.Wait()
		if sizeCalls != 1 || len(sent) != 1 {
			t.Fatalf("size lookups = %d, resizes = %d, want 1 and 1", sizeCalls, len(sent))
		}
		stop()
	})
}

func receiveWindowChange(t *testing.T, changes <-chan [2]int) [2]int {
	t.Helper()
	select {
	case change := <-changes:
		return change
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for window change")
		return [2]int{}
	}
}
