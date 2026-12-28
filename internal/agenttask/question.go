package agenttask

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	questionOpen  = "<devsy-question>"
	questionClose = "</devsy-question>"

	maxOptions = 6

	askInstruction = "Nobody can answer you while you work. If you cannot continue without " +
		"a decision from the person who gave you this task, stop and end your reply with this " +
		"block and nothing after it:\n" + questionOpen +
		`{"question": "your question", "options": ["first choice", "second choice"]}` +
		questionClose + "\nLeave options out when any answer is possible. " +
		"Otherwise finish the task without asking."
)

type question struct {
	Text    string   `json:"question"`
	Options []string `json:"options"`
}

func withAskInstruction(task string) string {
	return task + "\n\n" + askInstruction
}

func parseQuestion(message string) (question, bool) {
	text := strings.TrimRight(message, " \t\r\n`")
	body, ok := strings.CutSuffix(text, questionClose)
	if !ok {
		return question{}, false
	}
	start := strings.LastIndex(body, questionOpen)
	if start < 0 {
		return question{}, false
	}
	body = strings.TrimSpace(body[start+len(questionOpen):])
	found := question{}
	if json.Unmarshal([]byte(body), &found) != nil {
		found = question{Text: body}
	}
	found.Options = slices.DeleteFunc(found.Options, func(option string) bool {
		return strings.TrimSpace(option) == ""
	})
	found.Options = found.Options[:min(len(found.Options), maxOptions)]
	return found, strings.TrimSpace(found.Text) != ""
}

func questionID(state *State) string {
	created := strconv.FormatInt(state.Created.UnixNano(), 36)
	return fmt.Sprintf("%s-%d-%s", state.Name, state.Turn, created)
}

func withdrawQuestion(state *State) {
	state.Status, state.Error = StatusStopped, "stopped without an answer to its question"
	state.Question, state.QuestionID, state.Options = "", "", nil
}

func lastMessageLine(message string) string {
	message = strings.TrimSpace(message)
	return clip(strings.TrimSpace(message[strings.LastIndexByte(message, '\n')+1:]))
}
