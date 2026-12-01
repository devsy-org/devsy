//go:build !windows

package channel

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHubWaitsForSessionReadiness(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	a := openHubChannel(t, hub, "a", filepath.Join(dir, "a.sock"))
	b := openHubChannel(t, hub, "b", filepath.Join(dir, "b.sock"))
	sendHubReady(t, a.Socket(), readyV2)
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	require.NoError(t, hub.Wait(ctx, "a"))

	unready, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	require.ErrorIs(t, hub.Wait(unready, "b"), context.DeadlineExceeded)
	sendHubReady(t, b.Socket(), readyV2)
	require.NoError(t, hub.Wait(ctx, "b"))
}

func TestHubCloseSessionClosesOnlyTheNamedChannel(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	sink := &sinkStub{}
	aPath := filepath.Join(dir, "a.sock")
	a, err := hub.Open("a", aPath, sink)
	require.NoError(t, err)
	b := openHubChannel(t, hub, "b", filepath.Join(dir, "b.sock"))
	require.NoError(t, hub.CloseSession("a", sink))
	require.NoError(t, hub.CloseSession("a", sink))
	require.ErrorIs(t, hub.Wait(t.Context(), "a"), errSessionNotOpen)
	_, err = os.Lstat(a.Socket())
	require.ErrorIs(t, err, os.ErrNotExist)
	sendHubReady(t, b.Socket(), readyV2)
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	require.NoError(t, hub.Wait(ctx, "b"))
}

func TestHubCloseSessionLeavesAChannelServingAnotherSink(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	owner, caller := &sinkStub{}, &sinkStub{}
	ch, err := hub.Open("a", filepath.Join(dir, "a.sock"), owner)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ch.Close()) })
	require.NoError(t, hub.CloseSession("a", caller))
	_, err = os.Lstat(ch.Socket())
	require.NoError(t, err)
	require.NoError(t, hub.CloseSession("a", owner))
	_, err = os.Lstat(ch.Socket())
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestHubReportsAVersionMismatchAtOnce(t *testing.T) {
	for name, tt := range map[string]struct {
		line    string
		sidecar uint64
		text    string
	}{
		"missing": {readyWithoutVersion, 0, "version is missing but this pool speaks version 2"},
		"old":     {readyV1, 1, "version is 1 but this pool speaks version 2"},
	} {
		t.Run(name, func(t *testing.T) {
			hub := NewHub(nil)
			ch := openHubChannel(t, hub, name, filepath.Join(shortDir(t), "ready.sock"))
			sendHubReady(t, ch.Socket(), tt.line)
			require.Eventually(t, func() bool { return ch.Stats().Invalid == 1 }, waitFor, waitTick)
			ctx, cancel := context.WithTimeout(t.Context(), waitFor)
			defer cancel()
			err := hub.Wait(ctx, name)
			require.ErrorIs(t, err, ErrProtocolMismatch)
			require.NoError(t, ctx.Err(), "the mismatch must not wait for the deadline")
			var mismatch *MismatchError
			require.ErrorAs(t, err, &mismatch)
			require.Equal(t, tt.sidecar, mismatch.Sidecar)
			require.ErrorContains(t, err, tt.text)
			assertStillWaiting(t, ch.server.Ready())
		})
	}
}

func TestHubInvalidReadyTimesOut(t *testing.T) {
	for name, line := range map[string]string{
		"malformed":      `{"t":"ready","proto":2,"healthy":true,"extra":1}`,
		"unhealthy":      readyUnhealthy,
		"missing health": `{"t":"ready","proto":2}`,
	} {
		t.Run(name, func(t *testing.T) {
			hub := NewHub(nil)
			ch := openHubChannel(t, hub, "bad", filepath.Join(shortDir(t), "ready.sock"))
			sendHubReady(t, ch.Socket(), line)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
			defer cancel()
			require.ErrorIs(t, hub.Wait(ctx, "bad"), context.DeadlineExceeded)
			assertStillWaiting(t, ch.server.Ready())
			assertStillWaiting(t, ch.server.Mismatch())
		})
	}
}

func assertStillWaiting(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
		t.Fatal("received an unexpected readiness signal")
	default:
	}
}

func TestHubCompatibleReadyAfterAMismatchWins(t *testing.T) {
	hub := NewHub(nil)
	ch := openHubChannel(t, hub, "swap", filepath.Join(shortDir(t), "ready.sock"))
	sendHubReady(t, ch.Socket(), readyWrongVersion)
	require.Eventually(t, func() bool { return ch.Stats().Invalid == 1 }, waitFor, waitTick)
	sendHubReady(t, ch.Socket(), readyV2)
	require.Eventually(t, func() bool {
		select {
		case <-ch.server.Ready():
			return true
		default:
			return false
		}
	}, waitFor, waitTick)
	select {
	case <-ch.server.Mismatch():
	default:
		require.FailNow(t, "the mismatch was not reported")
	}
	require.NoError(t, ch.mismatchResult(), "a compatible ready after a mismatch wins")
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	require.NoError(t, hub.Wait(ctx, "swap"))
}

func TestHubMismatchOnAStoppedChannelReportsTheStop(t *testing.T) {
	hub := NewHub(nil)
	ch, err := hub.Open("stopped", filepath.Join(shortDir(t), "ready.sock"), &sinkStub{})
	require.NoError(t, err)
	sendHubReady(t, ch.Socket(), readyWrongVersion)
	require.Eventually(t, func() bool {
		select {
		case <-ch.server.Mismatch():
			return true
		default:
			return false
		}
	}, waitFor, waitTick)
	var mismatch *MismatchError
	require.ErrorAs(t, ch.mismatchResult(), &mismatch)
	require.NoError(t, ch.Close())
	require.ErrorIs(t, ch.mismatchResult(), errChannelStopped)
	require.NotErrorIs(t, ch.mismatchResult(), ErrProtocolMismatch)
}

func TestMismatchErrorIsAFreshCopyPerWaiter(t *testing.T) {
	srv, err := NewServer(&sinkStub{}, nil)
	require.NoError(t, err)
	ready := false
	srv.dispatch([]byte(readyWrongVersion), &ready)
	first, ok := srv.mismatchError().(*MismatchError)
	require.True(t, ok)
	first.Sidecar = 99
	second, ok := srv.mismatchError().(*MismatchError)
	require.True(t, ok)
	require.Equal(t, uint64(3), second.Sidecar)
}

func TestHubRejectsUnknownSession(t *testing.T) {
	hub := NewHub(nil)
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	require.ErrorIs(t, hub.Wait(ctx, "unknown"), errSessionNotOpen)
	require.NoError(t, ctx.Err())
}

func TestHubRejectsDuplicateWithoutOpeningAnotherSocket(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	openHubChannel(t, hub, "same", filepath.Join(dir, "first.sock"))
	second := filepath.Join(dir, "second.sock")
	_, err := hub.Open("same", second, &sinkStub{})
	require.ErrorContains(t, err, "already open")
	_, err = os.Lstat(second)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestHubOpenFailuresLeaveNoRegistrationOrSocket(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	path := filepath.Join(dir, "open.sock")
	_, err := hub.Open("", path, &sinkStub{})
	require.ErrorContains(t, err, "empty")
	_, err = hub.Open("session", path, nil)
	require.ErrorContains(t, err, "needs a sink")
	_, err = hub.Open(
		"session",
		filepath.Join(dir, strings.Repeat("x", maxSocketPath)),
		&sinkStub{},
	)
	require.ErrorContains(t, err, "longer than")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, hub.Wait(ctx, "session"), errSessionNotOpen)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
	openHubChannel(t, hub, "session", path)
}

func TestHubCloseUnregistersAndUnblocksWait(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	path := filepath.Join(dir, "close.sock")
	ch := openHubChannel(t, hub, "session", path)
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	waiting := &observedWait{Context: ctx, entered: make(chan struct{}, 1)}
	result := make(chan error, 1)
	go func() { result <- hub.Wait(waiting, "session") }()
	select {
	case <-waiting.entered:
	case <-ctx.Done():
		t.Fatal("Wait never entered")
	}
	require.NoError(t, ch.Close())
	select {
	case err := <-result:
		require.ErrorIs(t, err, errChannelStopped)
	case <-ctx.Done():
		t.Fatal("Wait did not return after Close")
	}
	require.ErrorIs(t, hub.Wait(ctx, "session"), errSessionNotOpen)
	_, err := os.Lstat(path)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.DirExists(t, dir)
	require.NoError(t, ch.Close())
	openHubChannel(t, hub, "session", path)
}

func TestHubWaitRejectsReadyChannelAfterClose(t *testing.T) {
	hub := NewHub(nil)
	ch := openHubChannel(t, hub, "session", filepath.Join(shortDir(t), "ready.sock"))
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	sendHubReady(t, ch.Socket(), readyV2)
	require.NoError(t, hub.Wait(ctx, "session"))
	require.NoError(t, ch.Close())

	// A waiter that already looked up the channel can reach wait after Close.
	for i := range 200 {
		require.ErrorIs(t, ch.wait(ctx), errChannelStopped, "attempt %d", i)
	}
}

func newWaitChannel(t *testing.T, lines ...string) *Channel {
	t.Helper()
	srv, err := NewServer(&sinkStub{}, nil)
	require.NoError(t, err)
	ready := false
	for _, line := range lines {
		srv.dispatch([]byte(line), &ready)
	}
	return &Channel{closing: make(chan struct{}), done: make(chan struct{}), server: srv}
}

func TestWaitStoppedSignals(t *testing.T) {
	for name, stop := range map[string]func(*Channel){
		"closing": func(ch *Channel) { close(ch.closing) },
		"done":    func(ch *Channel) { close(ch.done) },
	} {
		t.Run(name, func(t *testing.T) {
			ch := newWaitChannel(t)
			stop(ch)
			err := ch.wait(t.Context())
			require.ErrorIs(t, err, errChannelStopped)
			require.EqualError(t, err, "egress session channel stopped")
		})
	}
}

func TestWaitReadyAndStoppedSignals(t *testing.T) {
	for name, stop := range map[string]func(*Channel){
		"closing": func(ch *Channel) { close(ch.closing) },
		"done":    func(ch *Channel) { close(ch.done) },
	} {
		t.Run(name, func(t *testing.T) {
			ch := newWaitChannel(t, readyV2)
			stop(ch)
			for i := range 200 {
				require.ErrorIs(t, ch.wait(t.Context()), errChannelStopped, "attempt %d", i)
			}
		})
	}
}

func TestWaitReadyOnly(t *testing.T) {
	require.NoError(t, newWaitChannel(t, readyV2).wait(t.Context()))
}

func TestWaitContextErrors(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	for name, tt := range map[string]struct {
		ctx  context.Context
		err  error
		text string
	}{
		"cancelled": {cancelled, context.Canceled, "wait for egress readiness: context canceled"},
		"expired":   {expired, context.DeadlineExceeded, "wait for egress readiness: context deadline exceeded"},
	} {
		t.Run(name, func(t *testing.T) {
			err := newWaitChannel(t).wait(tt.ctx)
			require.ErrorIs(t, err, tt.err)
			require.EqualError(t, err, tt.text)
		})
	}
}

func TestWaitReadyWithCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ch := newWaitChannel(t, readyV2)
	for i := range 200 {
		err := ch.wait(ctx)
		require.ErrorIs(t, err, context.Canceled, "attempt %d", i)
		require.EqualError(t, err, "wait for egress readiness: context canceled")
	}
}

func TestWaitMismatchOnly(t *testing.T) {
	ch := newWaitChannel(t, readyWrongVersion)
	err := ch.wait(t.Context())
	require.ErrorIs(t, err, ErrProtocolMismatch)
	require.NotErrorIs(t, err, errChannelStopped)
	var mismatch *MismatchError
	require.ErrorAs(t, err, &mismatch)
	require.Equal(t, uint64(3), mismatch.Sidecar)
}

func TestWaitMismatchThenReady(t *testing.T) {
	ch := newWaitChannel(t, readyWrongVersion, readyV2)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for i := range 200 {
		require.NoError(t, ch.wait(t.Context()), "attempt %d", i)
		err := ch.wait(ctx)
		require.ErrorIs(t, err, context.Canceled, "attempt %d", i)
		require.EqualError(t, err, "wait for egress readiness: context canceled")
	}
}

func TestWaitMismatchAndClosing(t *testing.T) {
	ch := newWaitChannel(t, readyWrongVersion)
	close(ch.closing)
	for i := range 200 {
		err := ch.wait(t.Context())
		require.ErrorIs(t, err, errChannelStopped, "attempt %d", i)
		require.NotErrorIs(t, err, ErrProtocolMismatch)
	}
}

func TestHubCloseHookRunsOnceAfterCleanup(t *testing.T) {
	hub := NewHub(nil)
	path := filepath.Join(shortDir(t), "hook.sock")
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	calls := 0
	hook := WithOnClosed(func() {
		calls++
		require.ErrorIs(t, hub.Wait(ctx, "session"), errSessionNotOpen)
		_, err := os.Lstat(path)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
	ch, err := hub.Open("session", path, &sinkStub{}, hook)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ch.Close()) })
	require.Zero(t, calls)
	require.NoError(t, ch.Close())
	require.NoError(t, ch.Close())
	require.Equal(t, 1, calls)
}

func TestHubCloseRetriesOnlySocketRemoval(t *testing.T) {
	hub := NewHub(nil)
	path := filepath.Join(shortDir(t), "retry.sock")
	ch := openHubChannel(t, hub, "session", path)
	calls := 0
	ch.unlinkSocket = func(path string) error {
		calls++
		if calls == 1 {
			return os.ErrPermission
		}
		return os.Remove(path)
	}
	require.NoError(t, ch.Close())
	require.NoError(t, ch.Close())
	require.Equal(t, 2, calls)
	require.NoFileExists(t, path)
}

type observedWait struct {
	context.Context
	entered chan struct{}
}

func TestHubClosePreservesReplacementSocket(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	path := filepath.Join(dir, "event.sock")
	old := openHubChannel(t, hub, "old", path)
	require.NoError(t, os.Rename(path, filepath.Join(dir, "moved.sock")))
	newChannel := openHubChannel(t, hub, "new", path)
	require.NoError(t, old.Close())
	sendHubReady(t, newChannel.Socket(), readyV2)
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	require.NoError(t, hub.Wait(ctx, "new"))
}

func TestHubCloseLocksOnlySocketCleanup(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	ch := openHubChannel(t, hub, "old", filepath.Join(dir, "old.sock"))
	ch.cancel()
	waitForHubSignal(t, ch.done)

	canceled, drained := make(chan struct{}), make(chan struct{})
	ch.cancel = func() { close(canceled) }
	ch.done = drained
	socketCleanupLocked := false
	ch.unlinkSocket = func(path string) error {
		if hub.mu.TryLock() {
			hub.mu.Unlock()
		} else {
			socketCleanupLocked = true
		}
		return os.Remove(path)
	}
	result := make(chan error, 1)
	go func() { result <- ch.Close() }()
	func() {
		defer close(drained)
		waitForHubSignal(t, canceled)
		require.True(t, hub.mu.TryLock(), "Close holds the hub lock during drain")
		hub.mu.Unlock()
		openHubChannel(t, hub, "other", filepath.Join(dir, "other.sock"))
	}()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(waitFor):
		t.Fatal("Close did not finish")
	}
	require.True(t, socketCleanupLocked, "Close unlinked its socket without the hub lock")
	_, err := os.Lstat(ch.Socket())
	require.ErrorIs(t, err, os.ErrNotExist)
}

func waitForHubSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(waitFor):
		t.Fatal("timed out waiting for channel signal")
	}
}

func (c *observedWait) Done() <-chan struct{} {
	c.entered <- struct{}{}
	return c.Context.Done()
}

func TestHubConcurrentSessions(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	for i := range 8 {
		session := fmt.Sprintf("session-%d", i)
		t.Run(session, func(t *testing.T) {
			t.Parallel()
			ch := openHubChannel(t, hub, session, filepath.Join(dir, session+".sock"))
			sendHubReady(t, ch.Socket(), readyV2)
			ctx, cancel := context.WithTimeout(t.Context(), waitFor)
			defer cancel()
			require.NoError(t, hub.Wait(ctx, session))
			require.NoError(t, ch.Close())
			require.ErrorIs(t, hub.Wait(ctx, session), errSessionNotOpen)
		})
	}
}

func openHubChannel(t *testing.T, hub *Hub, session, path string) *Channel {
	t.Helper()
	ch, err := hub.Open(session, path, &sinkStub{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ch.Close()) })
	require.Equal(t, path, ch.Socket())
	info, err := os.Lstat(path)
	require.NoError(t, err)
	require.Equal(t, os.ModeSocket|0o600, info.Mode())
	return ch
}

func sendHubReady(t *testing.T, path, line string) {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, waitFor)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetWriteDeadline(time.Now().Add(waitFor)))
	_, err = io.WriteString(conn, line+"\n")
	require.NoError(t, err)
}
