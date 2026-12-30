package workspace

import (
	"bytes"
	"testing"

	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupVerdictGuidance(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict workspacelogs.SetupVerdict
		prefix  string
		passed  bool
	}{
		{"passed", workspacelogs.SetupVerdict{Passed: true, Complete: true}, "Passed:", true},
		{"failed command", workspacelogs.SetupVerdict{CommandState: workspacelogs.CommandFailed}, "Failed:", false},
		{"failed hook", workspacelogs.SetupVerdict{Failed: []string{"hook"}}, "Failed:", false},
		{"incomplete", workspacelogs.SetupVerdict{Unresolved: []string{"hook"}}, "Incomplete:", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.verdict.RunID = "run' 1"
			var buf bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetOut(&buf)
			target := setupTarget{workspaceID: "work space", context: "team"}
			err := printSetupVerdict(cmd, output.ModeText, target, &tc.verdict)
			if tc.passed {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			assert.True(t, bytes.HasPrefix(buf.Bytes(), []byte(tc.prefix)))
			assert.Contains(
				t,
				buf.String(),
				`devsy workspace logs 'work space' --source setup --run 'run'"'"' 1' --context team`,
			)
			assert.Contains(t, buf.String(), "failed=")
			assert.Contains(t, buf.String(), "unresolved=")
		})
	}
}
