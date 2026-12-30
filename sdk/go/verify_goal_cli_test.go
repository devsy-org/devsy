package devsy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	goalEvidenceID   = "sdk-evidence-example"
	goalEvidenceFile = "check output.txt"
	goalRecordFile   = "record.json"
	goalDelivered    = "delivered"
)

type goalVerificationCLI struct {
	client *Client
	dir    string
}

func goalVerificationBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("DEVSY_SDK_E2E_BINARY")
	if binary == "" {
		t.Skip("DEVSY_SDK_E2E_BINARY is not set")
	}
	return binary
}

func newGoalVerificationCLI(t *testing.T, binary string) goalVerificationCLI {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "goal evidence")
	check(t, os.CopyFS(dir, os.DirFS("../conformance/testdata/goal-evidence")))
	client, err := New(Options{
		Binary: binary,
		Home:   home,
		Env:    []string{"HOME=" + home, "USERPROFILE=" + home, "DEVSY_DISABLE_TELEMETRY=true"},
	})
	check(t, err)
	return goalVerificationCLI{client: client, dir: dir}
}

func TestVerifyGoalCLIVerdicts(t *testing.T) {
	binary := goalVerificationBinary(t)
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, string)
		want    GoalVerification
	}{
		{
			name: goalDelivered,
			want: GoalVerification{ID: goalEvidenceID, Outcome: goalDelivered, Matches: true, Problems: []string{}},
		},
		{
			name:    "rejected",
			prepare: rejectFixtureGoal,
			want:    GoalVerification{ID: "sdk-rejected-example", Outcome: "rejected", Matches: true, Problems: []string{}},
		},
		{
			name: "changed evidence",
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				check(t, os.WriteFile(filepath.Join(dir, goalEvidenceFile), []byte("changed"), 0o600))
			},
			want: GoalVerification{ID: goalEvidenceID, Outcome: goalDelivered, Problems: []string{
				"local check: evidence check output.txt was changed after the check",
			}},
		},
		{
			name: "missing evidence",
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				check(t, os.Remove(filepath.Join(dir, goalEvidenceFile)))
			},
			want: GoalVerification{ID: goalEvidenceID, Outcome: goalDelivered, Problems: []string{
				"local check: evidence check output.txt is missing",
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newGoalVerificationCLI(t, binary)
			if tc.prepare != nil {
				tc.prepare(t, run.dir)
			}
			got, err := run.client.VerifyGoal(t.Context(), run.dir)
			check(t, err)
			if !reflect.DeepEqual(got, &tc.want) {
				t.Fatalf("VerifyGoal = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func rejectFixtureGoal(t *testing.T, dir string) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	check(t, err)
	t.Cleanup(func() { check(t, root.Close()) })
	data, err := root.ReadFile(goalRecordFile)
	check(t, err)
	var record map[string]json.RawMessage
	check(t, json.Unmarshal(data, &record))
	record["id"] = json.RawMessage(`"sdk-rejected-example"`)
	record["outcome"] = json.RawMessage(`"rejected"`)
	data, err = json.Marshal(record)
	check(t, err)
	check(t, root.WriteFile(goalRecordFile, data, 0o600))
}

func TestVerifyGoalCLIErrors(t *testing.T) {
	binary := goalVerificationBinary(t)
	for _, tc := range []struct {
		name       string
		prepare    func(string) error
		diagnostic string
	}{
		{name: "missing record", prepare: os.Remove, diagnostic: goalRecordFile},
		{
			name:       "malformed record",
			prepare:    func(path string) error { return os.WriteFile(path, []byte("!"), 0o600) },
			diagnostic: "invalid character",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newGoalVerificationCLI(t, binary)
			check(t, tc.prepare(filepath.Join(run.dir, goalRecordFile)))
			verdict, err := run.client.VerifyGoal(t.Context(), run.dir)
			var reported *Error
			if verdict != nil || !errors.As(err, &reported) || reported.ExitCode != 1 ||
				!strings.Contains(reported.Message, tc.diagnostic) {
				t.Fatalf(
					"VerifyGoal = %+v, %v; want no verdict and an exit 1 error containing %q",
					verdict, err, tc.diagnostic,
				)
			}
		})
	}
}
