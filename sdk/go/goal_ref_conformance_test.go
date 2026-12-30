package devsy

import (
	"encoding/json"
	"os"
	"testing"
)

type goalRefCaseInput struct {
	GoalRefOptions
	Repository string `json:"repository"`
	GoalID     string `json:"goalId"`
}

type goalRefCase struct {
	Name   string            `json:"name"`
	Input  goalRefCaseInput  `json:"input"`
	Args   []string          `json:"args"`
	Reply  fakeReply         `json:"reply"`
	Result json.RawMessage   `json:"result"`
	Error  *conformanceError `json:"error"`
}

func TestGoalRefConformance(t *testing.T) {
	data, err := os.ReadFile("../conformance/goal-ref-cases.json")
	check(t, err)
	var cases []goalRefCase
	check(t, json.Unmarshal(data, &cases))
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) { runGoalRefCase(t, tc) })
	}
}

func runGoalRefCase(t *testing.T, tc goalRefCase) {
	t.Helper()
	script := newScript(t, []fakeReply{tc.Reply})
	client, err := New(Options{Binary: os.Args[0], Env: append(os.Environ(), fakeDir+"="+script)})
	check(t, err)
	input := tc.Input
	verdict, err := client.VerifyGoalRef(
		t.Context(), input.Repository, input.GoalID, input.GoalRefOptions,
	)
	expectError(t, err, tc.Error)
	if tc.Result != nil {
		expectResult(t, verdict, tc.Result)
	} else if verdict != nil {
		t.Fatalf("got a verdict alongside the error: %+v", verdict)
	}
	calls := [][]string{}
	if tc.Args != nil {
		flags := []string{
			"--result-format=json", "--no-status", "--log-format=json", "--log-level=error",
			"--no-host-credentials=true",
		}
		calls = append(calls, append(flags, tc.Args...))
	}
	expectCalls(t, script, calls)
}
