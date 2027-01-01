//go:build linux || darwin

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

const detachedFrame = `{"v":1,"op":"run","detach":true,"request_id":"work","agent":{"argv":["agent"]}}`

const logsFrame = `{"v":1,"op":"logs","request_id":"work"}`

func TestDetachedJobOutlivesItsClientAndKeepsOutput(t *testing.T) {
	f := newFixture(t)
	f.b.QueueExec(provider.ExecResult{ExitCode: 3, Stdout: []byte("done")}, nil)
	release := make(chan struct{})
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	stop, result := f.start(t, 0)
	conn, first := openRun(t, f, detachedFrame)
	accepted := nextFrame(t, first)
	require.Equal(t, frameAccepted, accepted.Type)
	require.NoError(t, conn.Close())

	_, following := openRun(t, f, logsFrame)
	require.Equal(t, accepted.Session, nextFrame(t, following).Session)
	close(release)
	output, exit := readOutput(t, following)
	require.Equal(t, "done", output)
	require.EqualValues(t, 3, exit.Code)
	stop()
	require.NoError(t, receive(t, result))

	stop, result = f.start(t, 0)
	defer stop()
	_, replay := openRun(t, f, detachedFrame)
	require.True(t, *nextFrame(t, replay).Existing)
	_, saved := openRun(t, f, `{"v":1,"op":"logs","session":"`+accepted.Session+`"}`)
	output, exit = readOutput(t, saved)
	require.Equal(t, "done", output)
	require.EqualValues(t, 3, exit.Code)
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
	stop()
	require.NoError(t, receive(t, result))
}

func TestAttachedJobKeepsNoOutput(t *testing.T) {
	f := newFixture(t)
	f.b.QueueExec(provider.ExecResult{Stdout: []byte("private")}, nil)
	stop, result := f.start(t, 0)
	defer stop()
	_, first := openRun(t, f, runFrame)
	readExit(t, first)
	_, logs := openRun(t, f, logsFrame)
	refused := nextFrame(t, logs)
	require.Equal(t, frameError, refused.Type)
	require.Equal(t, "unavailable", refused.Code)
	require.NoDirExists(t, filepath.Join(f.layout.Dir(), outputsName))
	stop()
	require.NoError(t, receive(t, result))
}

func TestPruneRemovesOutputOfForgottenSessions(t *testing.T) {
	store := outputStore{dir: t.TempDir()}
	gone := "p-a-aaaaaaaaaa"
	require.NoError(t, store.write(gone, []frame{{Type: frameExit}}))
	store.prune(t.Context(), missingSessions{})
	_, err := os.Stat(store.path(gone))
	require.ErrorIs(t, err, os.ErrNotExist)
}

type missingSessions struct{}

func (missingSessions) Load(string) (session.Session, error) {
	return session.Session{}, session.ErrNotFound
}

func readOutput(t *testing.T, dec *json.Decoder) (string, frame) {
	t.Helper()
	var out strings.Builder
	for {
		f := nextFrame(t, dec)
		if f.Type == "stdout" {
			out.Write(f.Data)
		}
		if f.terminal() {
			return out.String(), f
		}
	}
}
