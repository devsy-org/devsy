package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	comparecmd "github.com/devsy-org/devsy/cmd/compare"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	matrixTool        = "compare_matrix"
	matrixName        = "reviewed"
	matrixFirst       = "z-first"
	matrixSecond      = "a-second"
	matrixCandidateID = "matrix-candidate"
)

func matrixFixture(t *testing.T) (compare.Store, compareMatrixInput) {
	t.Helper()
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	cfg := filepath.Join(home, "config.yaml")
	t.Setenv(config.EnvConfig, cfg)
	providers := []string{matrixFirst, matrixSecond}
	var data strings.Builder
	data.WriteString("contexts:\n  default:\n    providers:\n")
	pm := config.NewReadOnlyPathManager()
	for _, name := range providers {
		fmt.Fprintf(&data, "      %s:\n        initialized: true\n", name)
		dir, err := pm.ProviderDir(config.DefaultContext, name)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		manifest := fmt.Sprintf(`{"name":%q,"exec":{"command":["true"]}}`, name)
		require.NoError(
			t,
			os.WriteFile(filepath.Join(dir, provider.ProviderConfigFile), []byte(manifest), 0o600),
		)
	}
	require.NoError(t, os.WriteFile(cfg, []byte(data.String()), 0o600))
	store, err := comparecmd.OpenStore(&flags.GlobalFlags{})
	require.NoError(t, err)
	tree := strings.Repeat("a", 40)
	require.NoError(t, store.Save(&compare.Comparison{
		Name: matrixName,
		Base: strings.Repeat("b", 40),
		Candidates: []*compare.Candidate{
			{ID: matrixCandidateID, Tree: tree, State: compare.StateChanged, Files: 1},
		},
	}))
	return store, compareMatrixInput{
		Name:            matrixName,
		Candidate:       matrixCandidateID,
		RequireTree:     tree,
		TargetProviders: providers,
		TestCommand:     "true",
	}
}

type matrixRejection struct {
	name   string
	change func(*compareMatrixInput)
	want   string
}

func TestCompareMatrixRejectsUnsafeInputs(t *testing.T) {
	checkMatrixRejections(t, []matrixRejection{
		{
			"no targets",
			func(in *compareMatrixInput) { in.TargetProviders = []string{} },
			"between 1 and 16",
		},
		{
			"too many targets",
			func(in *compareMatrixInput) { in.TargetProviders = make([]string, 17) },
			"between 1 and 16",
		},
		{
			"duplicate",
			func(in *compareMatrixInput) { in.TargetProviders = []string{matrixFirst, matrixFirst} },
			"duplicate",
		},
		{
			"invalid provider",
			func(in *compareMatrixInput) { in.TargetProviders = []string{"../invalid"} },
			"invalid target provider",
		},
		{
			"unknown provider",
			func(in *compareMatrixInput) { in.TargetProviders = []string{"missing"} },
			"not initialized",
		},
		{"missing tree", func(in *compareMatrixInput) { in.RequireTree = "" }, "full Git tree"},
		{
			"stale tree",
			func(in *compareMatrixInput) { in.RequireTree = strings.Repeat("b", 40) },
			"no longer matches",
		},
		{"blank command", func(in *compareMatrixInput) { in.TestCommand = " " }, "test command"},
	})
}

func TestCompareMatrixRejectsInvalidLimits(t *testing.T) {
	checkMatrixRejections(t, []matrixRejection{
		{
			"zero timeout",
			func(in *compareMatrixInput) { in.TimeoutSeconds = new(0) },
			"timeout_seconds",
		},
		{
			"overflowing timeout",
			func(in *compareMatrixInput) { in.TimeoutSeconds = new(math.MaxInt) },
			"timeout_seconds",
		},
		{"zero parallel", func(in *compareMatrixInput) { in.Parallel = new(0) }, "parallel"},
		{"excess parallel", func(in *compareMatrixInput) { in.Parallel = new(17) }, "parallel"},
	})
}

func checkMatrixRejections(t *testing.T, cases []matrixRejection) {
	t.Helper()
	_, base := matrixFixture(t)
	client := connectServer(t.Context(), t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.change(&in)
			result, err := client.CallTool(
				t.Context(),
				&sdkmcp.CallToolParams{Name: matrixTool, Arguments: in},
			)
			require.NoError(t, err)
			require.True(t, result.IsError)
			text, ok := result.Content[0].(*sdkmcp.TextContent)
			require.True(t, ok)
			assert.Contains(t, text.Text, tc.want)
		})
	}
}

func TestCompareMatrixPreservesOrderedOperationalFailures(t *testing.T) {
	store, in := matrixFixture(t)
	client := connectServer(t.Context(), t)
	unlock, err := store.Lock(in.Name)
	require.NoError(t, err)
	locked, err := client.CallTool(
		t.Context(),
		&sdkmcp.CallToolParams{Name: matrixTool, Arguments: in},
	)
	unlock()
	require.NoError(t, err)
	require.True(t, locked.IsError)
	text, ok := locked.Content[0].(*sdkmcp.TextContent)
	require.True(t, ok)
	assert.Contains(t, text.Text, "comparison is in use")

	result, err := client.CallTool(
		t.Context(),
		&sdkmcp.CallToolParams{Name: matrixTool, Arguments: in},
	)
	require.NoError(t, err)
	require.True(t, result.IsError)
	data, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	var report compare.MatrixResult
	require.NoError(t, json.Unmarshal(data, &report))
	assert.Equal(t, in.Name, report.Comparison)
	assert.Equal(t, in.Candidate, report.Candidate)
	assert.Equal(t, in.RequireTree, report.Tree)
	assert.False(t, report.Passed)
	require.Len(t, report.Targets, 2)
	for i, target := range report.Targets {
		assert.Equal(t, in.TargetProviders[i], target.Provider)
		assert.False(t, target.Ran)
		assert.False(t, target.Passed)
		assert.Equal(t, compare.MatrixOutcomeNotRun, target.Outcome)
		assert.Equal(t, compare.MatrixReasonPreparation, target.Reason)
	}

	status, err := client.CallTool(t.Context(), &sdkmcp.CallToolParams{
		Name: "compare_status", Arguments: compareNameInput{Name: in.Name},
	})
	require.NoError(t, err)
	require.False(t, status.IsError)
	data, err = json.Marshal(status.StructuredContent)
	require.NoError(t, err)
	var output compareStatusOutput
	require.NoError(t, json.Unmarshal(data, &output))
	assert.Contains(
		t,
		output.Keep,
		"devsy agent compare keep reviewed <candidate> --require-tree=<tree>",
	)
}

func TestCompareMatrixRespectsFixedProviderAndOperationSlots(t *testing.T) {
	cmd := &ServeCmd{GlobalFlags: &flags.GlobalFlags{Provider: matrixFirst}}
	sem := newOpSemaphore(1)
	release, err := sem.acquire(t.Context())
	require.NoError(t, err)
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	in := compareMatrixInput{TargetProviders: []string{matrixFirst}}
	_, err = cmd.compareMatrix(ctx, in, sem)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "waiting for a free operation slot")
	in.TargetProviders = []string{matrixFirst, matrixSecond}
	_, err = cmd.compareMatrix(ctx, in, sem)
	require.ErrorContains(t, err, "server is fixed to provider")
}
