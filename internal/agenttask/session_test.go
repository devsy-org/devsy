//go:build !windows

package agenttask

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/codingagent"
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
	t.Setenv("DEVSY_HOME", t.TempDir())
	return newRepo(t)
}

func startStandIn(t *testing.T, store Store) {
	t.Helper()
	_, err := store.Start(t.Context(), Request{
		Name: talk, Task: "first task", Command: standInFirst,
		ResumeCommand: standInResume, SessionFormat: codingagent.Codex,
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
	t.Setenv("DEVSY_HOME", t.TempDir())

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
	t.Setenv("DEVSY_HOME", t.TempDir())
	state, err := store.Load(talk)
	require.NoError(t, err)
	state.Turn, state.Answer = 2, "and the tests"

	next, err := Supervisor{Store: store}.plan(state, io.Discard)
	require.NoError(t, err)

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
	t.Setenv("DEVSY_HOME", filepath.Join(home, "blocked"))
	require.NoError(t, os.WriteFile(filepath.Join(home, "blocked"), nil, 0o600))
	state, err := store.Load(talk)
	require.NoError(t, err)
	state.Turn = 2
	log := &bytes.Buffer{}

	next, err := Supervisor{Store: store, Log: log}.plan(state, io.Discard)
	require.NoError(t, err)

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
		ResumeCommand: standInResume, SessionFormat: codingagent.Codex,
	})
	require.NoError(t, err)
	require.Equal(t, StatusNoLogin, finished(t, store, talk).Status)

	reply(t, store, "")
	assert.Equal(t, withAskInstruction("first task"), content(t, store, "task.txt"))
	assert.NoFileExists(t, filepath.Join(store.Dir, "resumed.txt"))
}

func TestResumeRetriesAnswerAfterSignInFailure(t *testing.T) {
	store := followUpStore(t)
	command := `cat <<'END'
{"type":"thread.started","thread_id":"session"}
` + codexSays(t, askedBlock) + `
END`
	resume := `[ "$TASK_REVIEW_TEST_TOKEN" = test ] || exit 41
printf '%s' "$DEVSY_PROMPT" > delivered.txt`
	_, err := store.Start(t.Context(), Request{
		Name: talk, Command: command, ResumeCommand: resume, SessionFormat: codingagent.Codex,
		LoginExit: 41,
	})
	require.NoError(t, err)
	waiting := finished(t, store, talk)
	require.Equal(t, StatusWaiting, waiting.Status)
	_, err = store.Continue(t.Context(), Request{
		Name: talk, QuestionID: waiting.QuestionID, Answer: choiceKeep,
	})
	require.NoError(t, err)
	require.Equal(t, StatusNoLogin, finished(t, store, talk).Status)

	env := []string{"TASK_REVIEW_TEST_TOKEN=test"}
	_, err = store.Continue(t.Context(), Request{Name: talk, Env: env})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, talk).Status)
	assert.Equal(t, choiceKeep, content(t, store, "delivered.txt"))

	_, err = store.Continue(t.Context(), Request{Name: talk, Env: env})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, talk).Status)
	assert.Equal(t, continuePrompt, content(t, store, "delivered.txt"))
}

func TestResumeRetriesAnswerInterruptedBeforeDelivery(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{
		Name: talk, WaitingExit: 7,
		Command: `if [ "$DEVSY_TURN" = 1 ]; then echo 'Which way?'; exit 7; fi
printf '%s' "$DEVSY_ANSWER" > delivered.txt`,
	})
	require.NoError(t, err)
	waiting := finished(t, store, talk)
	require.Equal(t, StatusWaiting, waiting.Status)
	state, err := store.resume(
		Request{Name: talk, QuestionID: waiting.QuestionID, Answer: choiceLeft},
	)
	require.NoError(t, err)
	state.SupervisorPID, state.SupervisorTick = os.Getpid(), "different-process-start"
	require.NoError(t, store.save(state))
	observation, err := store.Observe(talk)
	require.NoError(t, err)
	require.Equal(t, StatusInterrupted, observation.Status)

	reply(t, store, "")
	assert.Equal(t, choiceLeft, content(t, store, "delivered.txt"))
}

func TestResumeRetriesAnswerAfterFailedStartWithLostSession(t *testing.T) {
	store := followUpStore(t)
	command := `if [ "$DEVSY_TURN" != 1 ]; then
  printf '%s' "$DEVSY_TASK" > delivered.txt
  exit 0
fi
cat <<'END'
{"type":"thread.started","thread_id":"session"}
` + codexSays(t, askedBlock) + `
END`
	_, err := store.Start(t.Context(), Request{
		Name:          talk,
		Command:       command,
		ResumeCommand: standInResume,
		SessionFormat: codingagent.Codex,
	})
	require.NoError(t, err)
	waiting := finished(t, store, talk)
	require.Equal(t, StatusWaiting, waiting.Status)
	waiting.Dir = filepath.Join(store.Dir, "missing")
	require.NoError(t, store.save(waiting))

	_, err = store.Continue(t.Context(), Request{
		Name: talk, QuestionID: waiting.QuestionID, Answer: choiceKeep,
	})
	require.ErrorContains(t, err, "start the agent")
	failed := finished(t, store, talk)
	require.Equal(t, StatusFailed, failed.Status)
	failed.Dir = store.Dir
	require.NoError(t, store.save(failed))
	require.NoError(t, os.Remove(store.sessionMarker(failed)))

	reply(t, store, "")
	delivered := content(t, store, "delivered.txt")
	assert.Contains(t, delivered, "You asked:\nKeep the old format?")
	assert.Contains(t, delivered, "The person now replies:\nKeep it")
}

func TestFailedSessionInvalidationDoesNotCreateMarker(t *testing.T) {
	store := followUpStore(t)
	startStandIn(t, store)
	state, err := store.Load(talk)
	require.NoError(t, err)
	state.Turn++
	marker := store.sessionMarker(state)
	require.NoError(t, os.Remove(marker))
	path := filepath.Join(store.taskDir(talk), stateFile)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o700))

	result := Supervisor{Store: store}.agent(t.Context(), state)

	require.ErrorContains(t, result.err, "forget the earlier agent session")
	assert.NoFileExists(t, marker)
}

func TestSessionIDs(t *testing.T) {
	lines := map[string]string{
		codingagent.Claude:   `{"type":"system","subtype":"init","session_id":"abc"}`,
		codingagent.Codex:    `{"type":"thread.started","thread_id":"abc"}`,
		codingagent.Gemini:   `{"type":"init","session_id":"abc"}`,
		codingagent.Copilot:  `{"type":"session.start","data":{"sessionId":"abc"}}`,
		codingagent.OpenCode: `{"type":"text","sessionID":"abc"}`,
		codingagent.Grok:     `{"type":"end","stopReason":"end_turn","sessionId":"abc"}`,
	}
	for format, line := range lines {
		log := "not json\n" + line + "\n{\"type\":\"tool\",\"session_id\":\"other\"}\n"
		store := writtenLog(t, log)
		found := Supervisor{Store: store}.session(&State{Name: "one", SessionFormat: format})
		assert.Equal(t, "abc", found, format)
	}
}

func TestGrokFinalMessage(t *testing.T) {
	log := `{"type":"text","data":"Looking. "}
{"type":"tool_call"}
{"type":"text","data":"Do you want "}
{"type":"text","data":"tabs?"}
{"type":"usage","usage":{"input_tokens":1}}
{"type":"end","stopReason":"end_turn","sessionId":"abc"}
`
	supervisor := Supervisor{Store: writtenLog(t, log)}
	state := &State{Name: "one", SessionFormat: codingagent.Grok}

	assert.Equal(t, "Do you want tabs?", supervisor.finalMessage(state, 0))
	assert.Equal(t, "abc", supervisor.session(state))
}

func writtenLog(t *testing.T, log string) Store {
	t.Helper()
	store := Store{Root: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(store.Root, "one"), 0o700))
	require.NoError(t, os.WriteFile(store.OutputPath("one"), []byte(log), 0o600))
	return store
}
