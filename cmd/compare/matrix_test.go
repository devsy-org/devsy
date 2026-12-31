package compare

import (
	"bytes"
	"testing"

	internalcompare "github.com/devsy-org/devsy/internal/compare"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestShowMatrixDistinguishesCheckAndCleanup(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	result := &internalcompare.MatrixResult{
		Tree: "tree",
		Targets: []internalcompare.TargetResult{
			{
				Provider: "down",
				Phase:    internalcompare.MatrixPhasePreparation,
				Outcome:  internalcompare.MatrixOutcomeNotRun,
				Reason:   internalcompare.MatrixReasonPreparation,
			},
			{
				Provider:      "leftover",
				Ran:           true,
				Phase:         internalcompare.MatrixPhaseCommand,
				Outcome:       internalcompare.MatrixOutcomePassed,
				CleanupFailed: true,
			},
		},
	}
	require.NoError(t, showMatrix(cmd, result))
	require.Contains(t, out.String(), "down: not run: preparation failed")
	require.Contains(t, out.String(), "devsy agent compare check")
	require.Contains(t, out.String(), "leftover: passed; workspace cleanup failed")
}
