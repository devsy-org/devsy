//go:build !windows

package agenttask

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/codingagent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const askedBlock = "I need a decision.\n<devsy-question>" +
	`{"question": "Keep the old format?", "options": ["Keep it", "Drop it"]}` +
	"</devsy-question>"

func codexSays(t *testing.T, text string) string {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		"type": "item.completed", "item": map[string]any{"type": "agent_message", "text": text},
	})
	require.NoError(t, err)
	return string(line)
}

const (
	choiceKeep = "Keep it"
	choiceLeft = "Left"
)

func TestBuiltInAgentAsksAndGetsTheReply(t *testing.T) {
	store := followUpStore(t)
	command := `printf '{"type":"thread.started","thread_id":"one"}\n'
cat <<'END'
` + codexSays(t, askedBlock) + `
END`
	resume := `cat <<'END'
` + codexSays(t, "Kept it.") + `
END`
	_, err := store.Start(t.Context(), Request{
		Name: talk, Task: "change the format", Command: command,
		ResumeCommand: resume, SessionFormat: codingagent.Codex,
	})
	require.NoError(t, err)

	state := finished(t, store, talk)
	assert.Equal(t, StatusWaiting, state.Status)
	assert.Equal(t, "Keep the old format?", state.Question)
	assert.Equal(t, []string{"Keep it", "Drop it"}, state.Options)
	asked := state.QuestionID
	assert.True(t, strings.HasPrefix(asked, "talk-1-"), asked)
	assert.Equal(t, "Keep the old format?", state.LastOutput)

	_, err = store.Continue(t.Context(), Request{Name: talk, Answer: "x", QuestionID: "obsolete"})
	require.ErrorContains(t, err, "no longer asking")

	_, err = store.Continue(t.Context(), Request{
		Name: talk, Answer: choiceKeep, QuestionID: asked,
	})
	require.NoError(t, err)
	state = finished(t, store, talk)
	assert.Equal(t, StatusDone, state.Status)
	assert.Empty(t, state.Question)
	assert.Empty(t, state.Options)
	assert.Empty(t, state.QuestionID)
	assert.Equal(t, "Kept it.", state.LastOutput)
}

func askingStore(t *testing.T) (Store, Request, *State) {
	t.Helper()
	store := followUpStore(t)
	request := Request{
		Name: talk, Task: "change the format", Command: "echo 'Which?'; exit 3",
		WaitingExit: 3,
	}
	_, err := store.Start(t.Context(), request)
	require.NoError(t, err)
	state := finished(t, store, talk)
	require.Equal(t, StatusWaiting, state.Status)
	return store, request, state
}

func TestReplacedTaskRefusesTheOldQuestion(t *testing.T) {
	store, request, first := askingStore(t)
	request.Replace = true
	_, err := store.Start(t.Context(), request)
	require.NoError(t, err)
	second := finished(t, store, talk)
	assert.NotEqual(t, first.QuestionID, second.QuestionID)

	_, err = store.Continue(t.Context(),
		Request{Name: talk, Answer: "x", QuestionID: first.QuestionID})
	require.ErrorContains(t, err, "no longer asking")
}

func TestWaitingTaskNeedsAnAnswer(t *testing.T) {
	store, _, asked := askingStore(t)
	_, err := store.Continue(t.Context(), Request{Name: talk, Answer: " \n"})
	require.ErrorContains(t, err, "waiting for your answer")

	state, err := store.Observe(talk)
	require.NoError(t, err)
	assert.Equal(t, asked.QuestionID, state.QuestionID)
	assert.Equal(t, 1, state.Turn)
}

func TestStopDropsTheQuestion(t *testing.T) {
	store, _, asked := askingStore(t)
	state, err := store.Stop(t.Context(), talk)
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, state.Status)
	assert.Empty(t, state.Question)
	assert.Empty(t, state.QuestionID)
	assert.NotEmpty(t, state.Error)

	_, err = store.Continue(t.Context(),
		Request{Name: talk, Answer: "x", QuestionID: asked.QuestionID})
	require.ErrorContains(t, err, "no longer asking")
}

func TestDiscardDropsTheQuestion(t *testing.T) {
	store, _, _ := askingStore(t)
	state, err := store.Discard(t.Context(), talk)
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, state.Status)
	assert.Empty(t, state.Question)
}

func TestAnswerWaitsForTheOtherTaskInTheFolder(t *testing.T) {
	store, _, _ := askingStore(t)
	_, err := store.Start(t.Context(), Request{Name: "other", Command: "sleep 60"})
	require.NoError(t, err)

	_, err = store.Continue(t.Context(), Request{Name: talk, Answer: "x"})
	require.ErrorContains(t, err, "task other is still working")

	_, err = store.Stop(t.Context(), "other")
	require.NoError(t, err)
}

func TestLegacyWaitingTaskAcceptsItsPublishedQuestionID(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{
		Name: talk, WaitingExit: 7,
		Command: `if [ -z "$DEVSY_ANSWER" ]; then echo 'Which way?'; exit 7; fi
printf '%s' "$DEVSY_ANSWER" > answer.txt`,
	})
	require.NoError(t, err)
	state := finished(t, store, talk)
	require.Equal(t, StatusWaiting, state.Status)
	state.QuestionID = ""
	require.NoError(t, store.save(state))

	state, err = store.Observe(talk)
	require.NoError(t, err)
	require.NotEmpty(t, state.QuestionID)
	_, err = store.Continue(t.Context(), Request{
		Name: talk, QuestionID: state.QuestionID, Answer: choiceLeft,
	})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, talk).Status)
	assert.Equal(t, choiceLeft, content(t, store, "answer.txt"))
}

func TestStreamedSecretsAreMaskedInSavedMessages(t *testing.T) {
	const secret = `part"two`
	for _, test := range []struct {
		name, first, second, want string
	}{
		{"message", `The token is part`, `"two`, "The token is ****"},
		{
			"question", `<devsy-question>{"question":"Use part`, `\"two?","options":["part\"two","Skip"]}</devsy-question>`,
			"Use ****?",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := newRepo(t)
			command := "cat <<'END'\n" + geminiMessage(t, test.first) + "\n" +
				geminiMessage(t, test.second) + "\nEND"
			_, err := store.Start(t.Context(), Request{
				Name: talk, Command: command, SessionFormat: codingagent.Gemini,
				Env: []string{"TOKEN=" + secret},
			})
			require.NoError(t, err)
			state := finished(t, store, talk)
			assert.Equal(t, test.want, state.Message)
			assert.Equal(t, test.want, state.LastOutput)
			if test.name == "question" {
				assert.Equal(t, StatusWaiting, state.Status)
				assert.Equal(t, test.want, state.Question)
				assert.Equal(t, []string{"****", "Skip"}, state.Options)
			}
			raw, err := os.ReadFile(filepath.Join(store.Root, talk, stateFile))
			require.NoError(t, err)
			assert.NotContains(t, string(raw), `part\"two`)
		})
	}
}

func geminiMessage(t *testing.T, text string) string {
	t.Helper()
	line, err := json.Marshal(map[string]string{
		"type": "message", "role": "assistant", "content": text,
	})
	require.NoError(t, err)
	return string(line)
}

func TestQuestionOptionsKeepTheirAnswerValues(t *testing.T) {
	options := []string{"file  name", strings.Repeat("x", 301), "-use-this"}
	body, err := json.Marshal(question{Text: "Which one?", Options: options})
	require.NoError(t, err)
	found, asked := parseQuestion(questionOpen + string(body) + questionClose)
	require.True(t, asked)
	assert.Equal(t, options, found.Options)
}

func TestQuestionOnlyCountsAtTheEndOfTheFinalMessage(t *testing.T) {
	_, asked := parseQuestion(askedBlock + "\nNever mind, I kept it.")
	assert.False(t, asked)
	_, asked = parseQuestion("The file holds <devsy-question>")
	assert.False(t, asked)

	found, asked := parseQuestion("<devsy-question>Which branch?</devsy-question>\n```\n")
	require.True(t, asked)
	assert.Equal(t, "Which branch?", found.Text)
	assert.Empty(t, found.Options)

	many := `<devsy-question>{"question":"q","options":["1","","2","3","4","5","6","7"]}` +
		"</devsy-question>"
	found, asked = parseQuestion(many)
	require.True(t, asked)
	assert.Equal(t, []string{"1", "2", "3", "4", "5", "6"}, found.Options)
	assert.Len(t, []rune(clip(strings.Repeat("a", 1000))), maxLineRunes+1)
}

func TestFinalMessagePerAgent(t *testing.T) {
	logs := map[string]string{
		codingagent.Claude: `{"type":"assistant","message":{}}
{"type":"result","result":"last words"}`,
		codingagent.Codex: `{"type":"item.completed","item":{"type":"agent_message","text":"first"}}
{"type":"item.completed","item":{"type":"agent_message","text":"last words"}}`,
		codingagent.Gemini: `{"type":"message","role":"user","content":"task"}
{"type":"message","role":"assistant","content":"first","delta":true}
{"type":"tool_use"}
{"type":"message","role":"assistant","content":"last ","delta":true}
{"type":"message","role":"assistant","content":"words","delta":true}
{"type":"result","status":"success"}`,
		codingagent.Copilot: `{"type":"assistant.message","data":{"content":"last words"}}
{"type":"assistant.message","data":{"content":""}}`,
		codingagent.OpenCode: `{"type":"step_start"}
{"type":"text","part":{"type":"text","text":"first"}}
{"type":"step_start"}
{"type":"text","part":{"type":"text","text":"last words"}}
{"type":"step_finish"}`,
	}
	for format, log := range logs {
		store := writtenLog(t, log)
		got := Supervisor{Store: store}.finalMessage(&State{Name: "one", SessionFormat: format}, 0)
		assert.Equal(t, "last words", got, format)
	}
}
