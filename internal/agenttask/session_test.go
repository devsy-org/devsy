//go:build !windows

package agenttask

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	talk         = "talk"
	standInFirst = `printf '{"type":"thread.started","thread_id":"s-%s"}\n' "$DEVSY_TURN"
printf '%s' "$DEVSY_TASK" > task.txt
printf '%s' "$DEVSY_SESSION" > session.txt
cat > input.txt`
	standInResume = `printf '%s|%s' "$DEVSY_SESSION" "$DEVSY_PROMPT" > resumed.txt
cat > input.txt`
)

func followUpStore(t *testing.T) Store {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return newRepo(t)
}

func startStandIn(t *testing.T, store Store) {
	t.Helper()
	_, err := store.Start(t.Context(), Request{
		Name: talk, Task: "first task", Command: standInFirst,
		ResumeCommand: standInResume, SessionFormat: SessionCodex,
	})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, talk).Status)
}

func reply(t *testing.T, store Store, answer string) *State {
	t.Helper()
	_, err := store.Continue(t.Context(), Request{Name: talk, Answer: answer})
	require.NoError(t, err)
	state := finished(t, store, talk)
	require.Equal(t, StatusDone, state.Status)
	return state
}

func content(t *testing.T, store Store, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(store.Dir, name)) // #nosec G304 -- a test file
	require.NoError(t, err)
	return string(raw)
}

func TestReplyResumesTheAgentSession(t *testing.T) {
	store := followUpStore(t)
	startStandIn(t, store)

	state := reply(t, store, "and the tests")
	assert.Equal(t, "s-1|and the tests", content(t, store, "resumed.txt"))
	assert.Empty(t, content(t, store, "input.txt"))
	assert.Equal(t, "s-1", state.SessionID)

	reply(t, store, "")
	assert.Equal(t, "s-1|"+continuePrompt, content(t, store, "resumed.txt"))
}

func TestReplyAfterTheSessionIsLostCarriesTheTask(t *testing.T) {
	store := followUpStore(t)
	startStandIn(t, store)
	t.Setenv("HOME", t.TempDir())

	reply(t, store, "and the tests")
	task := content(t, store, "task.txt")
	assert.Contains(t, task, "first task")
	assert.Contains(t, task, "and the tests")
	assert.Empty(t, content(t, store, "session.txt"))
	assert.Empty(t, content(t, store, "input.txt"))
	assert.NoFileExists(t, filepath.Join(store.Dir, "resumed.txt"))

	reply(t, store, "once more")
	assert.Equal(t, "s-2|once more", content(t, store, "resumed.txt"))
}

func TestFreshSessionIsSavedBeforeTheAgentStarts(t *testing.T) {
	store := followUpStore(t)
	startStandIn(t, store)
	t.Setenv("HOME", t.TempDir())
	state, err := store.Load(talk)
	require.NoError(t, err)
	state.Turn, state.Answer = 2, "and the tests"

	next := Supervisor{Store: store}.plan(state, io.Discard)

	assert.Empty(t, next.session)
	saved, err := store.Load(talk)
	require.NoError(t, err)
	assert.Empty(t, saved.SessionID)
	assert.Positive(t, saved.SessionOffset)
}

func TestSessionLookupErrorIsLogged(t *testing.T) {
	store := followUpStore(t)
	startStandIn(t, store)
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".devsy"), nil, 0o600))
	state, err := store.Load(talk)
	require.NoError(t, err)
	state.Turn = 2
	log := &bytes.Buffer{}

	next := Supervisor{Store: store, Log: log}.plan(state, io.Discard)

	assert.Empty(t, next.session)
	assert.Contains(t, log.String(), "look for the agent session")
}

func TestSignInFailureStartsTheTaskAgain(t *testing.T) {
	store := followUpStore(t)
	command := `echo '{"type":"thread.started","thread_id":"dead"}'
[ "$DEVSY_TURN" = 1 ] && exit 41
printf '%s' "$DEVSY_TASK" > task.txt`
	_, err := store.Start(t.Context(), Request{
		Name: talk, Task: "first task", Command: command, LoginExit: 41,
		ResumeCommand: standInResume, SessionFormat: SessionCodex,
	})
	require.NoError(t, err)
	require.Equal(t, StatusNoLogin, finished(t, store, talk).Status)

	reply(t, store, "")
	assert.Equal(t, withAskInstruction("first task"), content(t, store, "task.txt"))
	assert.NoFileExists(t, filepath.Join(store.Dir, "resumed.txt"))
}

func TestSessionIDs(t *testing.T) {
	lines := map[string]string{
		SessionClaude:   `{"type":"system","subtype":"init","session_id":"abc"}`,
		SessionCodex:    `{"type":"thread.started","thread_id":"abc"}`,
		SessionGemini:   `{"type":"init","session_id":"abc"}`,
		SessionCopilot:  `{"type":"session.start","data":{"sessionId":"abc"}}`,
		SessionOpenCode: `{"type":"text","sessionID":"abc"}`,
	}
	for format, line := range lines {
		log := "not json\n" + line + "\n{\"type\":\"tool\",\"session_id\":\"other\"}\n"
		store := writtenLog(t, log)
		found := Supervisor{Store: store}.session(&State{Name: "one", SessionFormat: format})
		assert.Equal(t, "abc", found, format)
	}
}

func writtenLog(t *testing.T, log string) Store {
	t.Helper()
	store := Store{Root: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(store.Root, "one"), 0o700))
	require.NoError(t, os.WriteFile(store.OutputPath("one"), []byte(log), 0o600))
	return store
}
