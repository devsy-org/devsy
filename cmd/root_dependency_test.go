package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/dependencytest"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/dependencies"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/terminal"
	"github.com/devsy-org/devsy/providers"
	"github.com/stretchr/testify/require"
)

const (
	inspectChild       = "DEVSY_TEST_DEPENDENCY_INSPECT"
	inspectTerminal    = "DEVSY_TEST_INSPECTION_TERMINAL"
	inspectTool        = "docker"
	inspectProvider    = "saved-docker"
	inspectDefault     = "default-docker"
	inspectContext     = "local-context"
	inspectOther       = "other-context"
	inspectCommand     = "inspect"
	inspectGroup       = "dependency"
	inspectPolicy      = "dependency_policy_blocked"
	inspectInvalid     = "invalid_dependency_inspection"
	dependencySecret   = "synthetic-private-inspection-marker"
	inspectJSONArg     = "--json"
	inspectHomeArg     = "--home"
	inspectContextArg  = "--context"
	inspectProviderArg = "--provider"
	inspectCompletion  = "__complete"
	inspectConfigTopic = "config"
)

func TestDependencyProcessChild(t *testing.T) {
	if os.Getenv(inspectChild) != "1" {
		return
	}
	terminal.IsTerminalOut = os.Getenv(inspectTerminal) == "1"
	os.Args = append([]string{devsy}, os.Args[3:]...)
	Execute()
}

func TestDependencyInspectPassiveReport(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.writeSavedProviders(t)
	dependencytest.Preserve(t, fixture.root)

	result := fixture.run(
		t,
		inspectHomeArg,
		fixture.home,
		inspectGroup,
		inspectCommand,
		inspectTool,
		inspectJSONArg,
		inspectContextArg,
		inspectContext,
		"--for-provider",
		inspectProvider,
	)
	report := result.report(t)
	require.Equal(t, "devsy.dependencies.report.v1", report.Schema)
	require.Equal(t, inspectContext, report.Target.ContextName)
	require.Equal(t, inspectProvider, report.Target.ProviderName)
	require.Len(t, report.Target.ConfigRevision, 64)
	require.Len(t, report.Target.ProviderConfigRevision, 64)
	require.Equal(t, "passive", report.SurveyMode)
	require.Equal(t, "unknown", report.Availability)
	require.Equal(t, "not_checked", report.Reachability)
	require.False(t, report.Executed)
	require.Empty(t, report.Actions)
	require.Len(t, report.Items, 1)
	item := report.Items[0]
	require.False(t, item.Executed)
	require.Equal(t, inspectTool, item.ID)
	require.True(t, item.Required)
	require.True(t, report.Target.TrustedBuiltinIdentity)
	require.Equal(t, inspectPolicy, item.ReasonCode)
	require.Empty(t, item.Candidates)
	require.NotContains(t, result.stdout, fixture.tool)
}

func TestDependencyInspectSelectionAndPlainOutput(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.writeSavedProviders(t)
	dependencytest.Preserve(t, fixture.root)

	defaultResult := fixture.run(t, inspectHomeArg, fixture.home, inspectGroup, inspectCommand, inspectTool).
		report(t)
	require.Equal(t, inspectOther, defaultResult.Target.ContextName)
	require.Equal(t, inspectDefault, defaultResult.Target.ProviderName)
	require.Equal(t, "unknown", defaultResult.Availability)
	require.Empty(t, defaultResult.Items[0].Candidates)
	override := fixture.run(
		t,
		inspectGroup,
		inspectCommand,
		inspectTool,
		inspectHomeArg,
		fixture.home,
		inspectContextArg,
		inspectContext,
		inspectProviderArg,
		inspectProvider,
		"--result-format=json",
	).report(t)
	require.Equal(t, inspectProvider, override.Target.ProviderName)
	again := fixture.run(t, inspectGroup, inspectCommand, inspectTool, inspectHomeArg, fixture.home,
		inspectContextArg, inspectContext, "--for-provider", inspectProvider).report(t)
	require.Equal(t, override.Target.ConfigRevision, again.Target.ConfigRevision)
	require.Equal(t, override.Target.ProviderConfigRevision, again.Target.ProviderConfigRevision)
	plain := fixture.run(
		t,
		inspectGroup,
		inspectCommand,
		inspectTool,
		inspectHomeArg,
		fixture.home,
		"--result-format=plain",
	)
	require.Zero(t, plain.code, "%s", plain.stderr)
	require.Empty(t, plain.stderr)
	require.Contains(t, plain.stdout, "reachability: not_checked")
	require.Contains(t, plain.stdout, "Executable lookup is disabled")
}

func TestDependencyInspectStartupDoesNotCreateRoots(t *testing.T) {
	fixture := newInspectionFixture(t)
	dependencytest.Preserve(t, fixture.root)
	for _, test := range []struct {
		name string
		args []string
	}{
		{"inspect help", []string{inspectGroup, inspectCommand, "--help"}},
		{"help topic", []string{dependencyHelpTopic, inspectGroup, inspectCommand}},
		{"help with separator", []string{dependencyHelpTopic, "--", inspectGroup, inspectCommand}},
		{
			"help with global flag",
			[]string{dependencyHelpTopic, inspectContextArg, inspectContext, inspectGroup, inspectCommand},
		},
		{"help before command", []string{"--help", inspectGroup, inspectCommand}},
		{"group help", []string{inspectGroup}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := fixture.run(t, test.args...)
			require.Zero(t, result.code, "%s", result.stderr)
			require.Empty(t, result.stderr)
			require.Contains(t, result.stdout, inspectCommand)
		})
	}
	for _, args := range [][]string{
		{inspectCompletion, inspectGroup},
		{inspectCompletion, inspectGroup, inspectCommand, inspectProviderArg, ""},
		{inspectCompletion, dependencyHelpTopic, inspectGroup},
		{"__completeNoDesc", dependencyHelpTopic, "--", inspectGroup, ""},
		{inspectCompletion, inspectContextArg, inspectContext, dependencyHelpTopic, inspectGroup, ""},
	} {
		result := fixture.run(t, args...)
		require.Zero(t, result.code)
		require.Equal(t, ":4\n", result.stdout)
		require.Empty(t, result.stderr)
	}
	checkInspectionError(
		t,
		fixture.run(t, inspectGroup, inspectCommand, inspectTool, inspectJSONArg),
		inspectPolicy,
	)
	checkInspectionError(
		t,
		fixture.run(t, "--"+dependencySecret, inspectGroup, inspectCommand),
		"UNKNOWN",
	)
	checkInspectionError(t, fixture.run(t, inspectGroup, dependencySecret), inspectInvalid)
	require.NoDirExists(t, fixture.home)
	require.NoDirExists(t, fixture.envHome)
}

func TestDependencyInspectRefusesModifiedManifest(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.tampered = true
	fixture.writeSavedProviders(t)
	dependencytest.Preserve(t, fixture.root)

	result := fixture.run(
		t,
		inspectGroup,
		inspectCommand,
		inspectTool,
		inspectHomeArg,
		fixture.home,
		inspectContextArg,
		inspectContext,
		"--for-provider",
		inspectProvider,
		inspectJSONArg,
	)
	checkInspectionError(t, result, inspectPolicy)
	require.Contains(t, result.stderr, "cannot be inspected passively")
}

func TestDependencyInspectSafeErrors(t *testing.T) {
	fixture := newInspectionFixture(t)
	fixture.writeSavedProviders(t)
	dependencytest.Preserve(t, fixture.root)
	for _, test := range []struct {
		name string
		args []string
		code string
	}{
		{"missing tool", nil, inspectInvalid},
		{"unknown flag", []string{"--" + dependencySecret}, inspectInvalid},
		{"wrong tool", []string{dependencySecret}, inspectPolicy},
		{"missing provider", []string{inspectTool, "--for-provider", dependencySecret}, inspectPolicy},
		{"empty override", []string{inspectTool, "--for-provider="}, inspectInvalid},
		{
			"conflicting override",
			[]string{inspectTool, inspectProviderArg, inspectDefault, "--for-provider", inspectProvider},
			inspectInvalid,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append(
				[]string{
					inspectGroup,
					inspectCommand,
					inspectHomeArg,
					fixture.home,
					inspectJSONArg,
				},
				test.args...)
			checkInspectionError(t, fixture.run(t, args...), test.code)
		})
	}
}

func TestDependencyInspectRefusesUnreadableOrPendingConfig(t *testing.T) {
	for _, test := range []struct{ name, file, content, want string }{
		{"invalid config", config.ConfigFile, "[synthetic: " + dependencySecret, "cannot read saved Devsy configuration"},
		{
			"pending deletion", config.ContextDeletionIntentFile, "invalid " + dependencySecret,
			"context deletion state is unresolved",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newInspectionFixture(t)
			fixture.writeSavedProviders(t)
			require.NoError(
				t,
				os.WriteFile(filepath.Join(fixture.home, test.file), []byte(test.content), 0o600),
			)
			dependencytest.Preserve(t, fixture.root)
			result := fixture.run(
				t,
				inspectGroup,
				inspectCommand,
				inspectTool,
				inspectHomeArg,
				fixture.home,
				inspectJSONArg,
			)
			checkInspectionError(t, result, inspectPolicy)
			require.Contains(t, result.stderr, test.want)
		})
	}
}

type inspectionFixture struct {
	root     string
	home     string
	envHome  string
	tool     string
	tampered bool
	env      []string
	changed  bool
}

func newInspectionFixture(t *testing.T) inspectionFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	tool := filepath.Join(root, "fixture-docker")
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	return inspectionFixture{
		root:    root,
		home:    filepath.Join(root, "explicit"),
		envHome: filepath.Join(root, "implicit"),
		tool:    tool,
	}
}

func (f inspectionFixture) writeSavedProviders(t *testing.T) {
	t.Helper()
	// The sentinel would change the preserved tree if started on Unix.
	sentinel := "#!/bin/sh\nprintf started > executed\nexit 97\n"
	require.NoError(t, os.WriteFile(f.tool, []byte(sentinel), 0o600))
	// #nosec G302 -- this synthetic executable must look like a usable candidate.
	require.NoError(t, os.Chmod(f.tool, 0o700))
	pm := config.NewReadOnlyPathManagerForHome(f.home)
	manifest := newInspectionManifest(t, inspectProvider)
	if f.tampered {
		manifest.Description = dependencySecret
	}
	toolPath := f.tool
	if f.changed {
		manifest.IconRevision = "synthetic-icon-revision"
		toolPath = filepath.Join(f.root, "other-tool")
	}
	writeInspectionManifest(t, pm, inspectContext, manifest)
	writeInspectionManifest(t, pm, inspectOther, newInspectionManifest(t, inspectDefault))
	settings := config.Config{
		DefaultContext: inspectOther,
		Contexts: map[string]*config.ContextConfig{
			inspectContext: inspectionContextRecord(inspectProvider, toolPath),
			inspectOther: inspectionContextRecord(
				inspectDefault,
				filepath.Join(f.root, "missing-docker"),
			),
		},
	}
	data, err := json.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(f.home, config.ConfigFile), data, 0o600))
}

func newInspectionManifest(t *testing.T, name string) *provider.ProviderConfig {
	t.Helper()
	manifest, err := provider.ParseProvider(
		strings.NewReader(providers.GetBuiltInProviders()[inspectTool]),
	)
	require.NoError(t, err)
	manifest.Name = name
	manifest.Source = provider.ProviderSource{Internal: true, Raw: inspectTool}
	return manifest
}

func writeInspectionManifest(
	t *testing.T,
	pm config.PathManager,
	ctx string,
	manifest *provider.ProviderConfig,
) {
	t.Helper()
	data, err := json.Marshal(manifest)
	require.NoError(t, err)
	dir, err := pm.ProviderDir(ctx, manifest.Name)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, provider.ProviderConfigFile), data, 0o600))
}

func inspectionContextRecord(name, path string) *config.ContextConfig {
	return &config.ContextConfig{
		DefaultProvider: name,
		Providers: map[string]*config.ProviderConfig{
			name: {
				Options: map[string]config.OptionValue{
					"DOCKER_PATH": {Value: path, UserProvided: true},
				},
			},
		},
	}
}

type inspectionProcessResult struct {
	code   int
	stdout string
	stderr string
}

func (f inspectionFixture) run(t *testing.T, args ...string) inspectionProcessResult {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	childArgs := append([]string{"-test.run=^TestDependencyProcessChild$", "--"}, args...)
	// #nosec G204 -- re-enter the current test binary with synthetic CLI arguments.
	child := exec.CommandContext(t.Context(), executable, childArgs...)
	child.Dir = f.root
	child.Env = []string{
		inspectChild + "=1",
		config.EnvHome + "=" + f.envHome,
		config.EnvDisableTelemetry + "=true",
		"HOME=" + f.root,
		"USERPROFILE=" + f.root,
		"APPDATA=" + f.root,
		"LOCALAPPDATA=" + f.root,
		"PATH=" + f.root,
		"PATHEXT=.EXE",
		"BASH_COMP_DEBUG_FILE=" + filepath.Join(f.root, "completion-debug"),
	}
	child.Env = append(child.Env, f.env...)
	var stdout, stderr bytes.Buffer
	child.Stdout, child.Stderr = &stdout, &stderr
	if err := child.Run(); err != nil {
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit)
		return inspectionProcessResult{
			code:   exit.ExitCode(),
			stdout: stdout.String(),
			stderr: stderr.String(),
		}
	}
	return inspectionProcessResult{stdout: stdout.String(), stderr: stderr.String()}
}

func (result inspectionProcessResult) report(t *testing.T) dependencies.Report {
	t.Helper()
	require.Zero(t, result.code, "%s", result.stderr)
	require.Empty(t, result.stderr)
	var report dependencies.Report
	require.NoError(t, json.Unmarshal([]byte(result.stdout), &report))
	return report
}

func checkInspectionError(t *testing.T, result inspectionProcessResult, code string) {
	t.Helper()
	require.Equal(t, 1, result.code)
	require.Empty(t, result.stdout)
	require.NotContains(t, result.stderr, dependencySecret)
	var envelope devcconfig.ErrorEnvelope
	require.NoError(t, json.Unmarshal([]byte(result.stderr), &envelope))
	require.Equal(t, "error", envelope.Outcome)
	require.Equal(t, code, envelope.Code)
}
