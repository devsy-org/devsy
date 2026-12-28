//go:build !windows

package agenttask

import (
	"encoding/json"
	"strings"
	"testing"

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
		ResumeCommand: resume, SessionFormat: SessionCodex,
	})
	require.NoError(t, err)

	state := finished(t, store, talk)
	assert.Equal(t, StatusWaiting, state.Status)
	assert.Equal(t, "Keep the old format?", state.Question)
	assert.Equal(t, []string{"Keep it", "Drop it"}, state.Options)
	assert.Equal(t, "talk-1", state.QuestionID)
	assert.Equal(t, "Keep the old format?", state.LastOutput)

	_, err = store.Continue(t.Context(), Request{Name: talk, Answer: "x", QuestionID: "talk-9"})
	require.ErrorContains(t, err, "no longer asking")

	_, err = store.Continue(t.Context(), Request{
		Name: talk, Answer: "Keep it", QuestionID: "talk-1",
	})
	require.NoError(t, err)
	state = finished(t, store, talk)
	assert.Equal(t, StatusDone, state.Status)
	assert.Empty(t, state.Question)
	assert.Empty(t, state.Options)
	assert.Empty(t, state.QuestionID)
	assert.Equal(t, "Kept it.", state.LastOutput)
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
		SessionClaude: `{"type":"assistant","message":{}}
{"type":"result","result":"last words"}`,
		SessionCodex: `{"type":"item.completed","item":{"type":"agent_message","text":"first"}}
{"type":"item.completed","item":{"type":"agent_message","text":"last words"}}`,
		SessionGemini: `{"type":"message","role":"user","content":"task"}
{"type":"message","role":"assistant","content":"first","delta":true}
{"type":"tool_use"}
{"type":"message","role":"assistant","content":"last ","delta":true}
{"type":"message","role":"assistant","content":"words","delta":true}
{"type":"result","status":"success"}`,
		SessionCopilot: `{"type":"assistant.message","data":{"content":"last words"}}
{"type":"assistant.message","data":{"content":""}}`,
		SessionOpenCode: `{"type":"step_start"}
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
