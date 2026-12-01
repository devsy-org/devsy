package list

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

type listCommandCase struct {
	name  string
	short string
	new   func(*flags.GlobalFlags) *cobra.Command
	run   func(context.Context, *flags.GlobalFlags) error
}

func listCommandCases() []listCommandCase {
	return []listCommandCase{
		{
			"clusters",
			"Lists clusters for the provider",
			NewClustersCmd,
			func(ctx context.Context, f *flags.GlobalFlags) error {
				return (&ClustersCmd{GlobalFlags: f}).Run(ctx)
			},
		},
		{
			"templates",
			"Lists templates for the provider",
			NewTemplatesCmd,
			func(ctx context.Context, f *flags.GlobalFlags) error {
				return (&TemplatesCmd{GlobalFlags: f}).Run(ctx)
			},
		},
	}
}

func TestListCommandMetadata(t *testing.T) {
	parent := NewCmd(&flags.GlobalFlags{})
	for _, tc := range listCommandCases() {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.new(&flags.GlobalFlags{})
			if cmd.Use != tc.name || cmd.Short != tc.short {
				t.Errorf("Use = %q, Short = %q", cmd.Use, cmd.Short)
			}
			if err := cmd.Args(cmd, nil); err != nil {
				t.Errorf("no args: %v", err)
			}
			if err := cmd.Args(cmd, []string{"x"}); err == nil {
				t.Error("extra argument accepted")
			}
			found, _, err := parent.Find([]string{tc.name})
			if err != nil || found.Name() != tc.name {
				t.Errorf("registered command = %v, error = %v", found, err)
			}
		})
	}
}

func invalidListConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func captureListStdout(t *testing.T, run func() error) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = writer
	t.Cleanup(func() {
		os.Stdout = old
		_ = writer.Close()
		_ = reader.Close()
	})
	runErr := run()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(output), runErr
}

func TestListCommandMissingProject(t *testing.T) {
	t.Setenv(platform.ProjectEnv, "")
	for _, tc := range listCommandCases() {
		t.Run(tc.name, func(t *testing.T) {
			f := &flags.GlobalFlags{Config: invalidListConfig(t)}
			output, err := captureListStdout(
				t,
				func() error { return tc.run(context.Background(), f) },
			)
			want := fmt.Sprintf("%s environment variable is empty", platform.ProjectEnv)
			if err == nil || err.Error() != want {
				t.Errorf("error = %v, want %q", err, want)
			}
			if output != "" {
				t.Errorf("stdout = %q, want empty", output)
			}
		})
	}
}

func TestListCommandMissingProjectThroughCobra(t *testing.T) {
	t.Setenv(platform.ProjectEnv, "")
	want := fmt.Sprintf("%s environment variable is empty", platform.ProjectEnv)
	for _, tc := range listCommandCases() {
		t.Run(tc.name, func(t *testing.T) {
			f := &flags.GlobalFlags{Config: invalidListConfig(t)}
			cmd := tc.new(f)
			cmd.SetArgs([]string{})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true

			output, err := captureListStdout(t, func() error {
				return cmd.ExecuteContext(t.Context())
			})
			require.EqualError(t, err, want)
			require.Empty(t, output)
		})
	}
}

func TestProjectListCmdPassesContext(t *testing.T) {
	ctx := t.Context()
	passedContext := false
	cmd := newProjectListCmd("list", "List project resources", func(got context.Context) error {
		passedContext = got == ctx
		return nil
	})
	cmd.SetArgs([]string{})

	require.NoError(t, cmd.ExecuteContext(ctx))
	require.True(t, passedContext, "RunE did not receive the execution context")
}

func TestListCommandInvalidConfig(t *testing.T) {
	t.Setenv(platform.ProjectEnv, "project")
	for _, tc := range listCommandCases() {
		t.Run(tc.name, func(t *testing.T) {
			f := &flags.GlobalFlags{Config: invalidListConfig(t)}
			output, err := captureListStdout(
				t,
				func() error { return tc.run(context.Background(), f) },
			)
			if err == nil {
				t.Error("expected client initialization error")
			}
			if output != "" {
				t.Errorf("stdout = %q, want empty", output)
			}
		})
	}
}
