package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/stretchr/testify/require"
)

func TestStartupPlanOutput(t *testing.T) {
	dir := t.TempDir()
	content := `{"image":"private-image","hostRequirements":{"cpus":2,"memory":"4gb","gpu":"optional"},` +
		`"privileged":true,"capAdd":["SYS_ADMIN","private-cap"],` +
		`"mounts":["type=bind,source=/private-path,target=/target"],` +
		`"initializeCommand":"touch private-command","postStartCommand":"private-command",` +
		`"remoteEnv":{"TOKEN":"private-env"},"waitFor":"postCreateCommand"}`
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(content), 0o600),
	)
	const jsonFormat = "json"
	for _, format := range []string{jsonFormat, "text"} {
		t.Run(format, func(t *testing.T) {
			var out bytes.Buffer
			c := newPlanCmd(&flags.GlobalFlags{ResultFormat: format})
			c.SetOut(&out)
			c.SetArgs([]string{"--workspace-folder", dir})
			require.NoError(t, c.Execute())
			for _, secret := range []string{"private-image", "private-cap", "/private-path", "private-command", "private-env"} {
				require.NotContains(t, out.String(), secret)
			}
			require.Contains(t, out.String(), "initializeCommand")
			require.Contains(t, out.String(), "SYS_ADMIN")
			require.Contains(t, out.String(), "postCreateCommand")
			if format == jsonFormat {
				var plan StartupPlan
				require.NoError(t, json.Unmarshal(out.Bytes(), &plan))
				require.Equal(t, "image", plan.Source)
				require.Equal(t, []string{"bind"}, plan.MountKinds)
				require.True(t, plan.Lifecycle[0].Declared)
				require.False(t, plan.Lifecycle[1].Declared)
				require.True(t, plan.Lifecycle[4].Declared)
				require.True(t, plan.Lifecycle[0].BeforeConnection)
				require.False(t, plan.Lifecycle[4].BeforeConnection)
				require.Equal(t, "host", plan.Lifecycle[0].Location)
			}
		})
	}
}

func TestStartupPlanTextBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, input, expected string
	}{
		{"empty", `{}`, "Host requirements: none declared\n" +
			"Access: privileged false; capabilities: none declared; mount kinds: none declared; other access declared: false\n" +
			"waitFor: updateContentCommand\nBefore connection: none declared\nAfter connection: none declared"},
		{
			"declared", `{"hostRequirements":{"cpus":2},"initializeCommand":"secret",` +
				`"onCreateCommand":"secret","postStartCommand":"secret","waitFor":"onCreateCommand"}`,
			"Host requirements: CPUs: 2\n" +
				"Access: privileged false; capabilities: none declared; " +
				"mount kinds: none declared; other access declared: false\n" +
				"waitFor: onCreateCommand\nBefore connection: initializeCommand (host), onCreateCommand (container)\n" +
				"After connection: postStartCommand (container)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := loadStartupPlan(t, tc.input)
			require.NoError(t, err)
			var out bytes.Buffer
			c := newPlanCmd(&flags.GlobalFlags{})
			c.SetOut(&out)
			require.NoError(t, writePlan(c, plan))
			require.Contains(t, out.String(), tc.expected)
			require.Contains(t, out.String(), "Features, image metadata")
			require.NotContains(t, out.String(), "secret")
			require.NotContains(t, out.String(), "CPUs: 0")
		})
	}
}

func TestStartupPlanAttachBoundary(t *testing.T) {
	const attach = `{"waitFor":"postAttachCommand","postStartCommand":"start","postAttachCommand":"attach"}`
	for _, tc := range []struct{ name, root, parent string }{
		{"direct", attach, ""},
		{"inherited", `{"extends":"./base.json"}`, attach},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(
				t,
				os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(tc.root), 0o600),
			)
			if tc.parent != "" {
				require.NoError(
					t,
					os.WriteFile(filepath.Join(dir, "base.json"), []byte(tc.parent), 0o600),
				)
			}

			text := renderAttachPlan(t, dir, "text")
			require.Contains(t, string(text), "waitFor: postStartCommand\n"+
				"Before connection: postStartCommand (container)\n"+
				"After connection: postAttachCommand (container)\n")

			var plan StartupPlan
			require.NoError(t, json.Unmarshal(renderAttachPlan(t, dir, "json"), &plan))
			require.Equal(t, "postStartCommand", plan.WaitFor)
			require.Subset(t, plan.Lifecycle, []planStep{
				{
					Name:             "postStartCommand",
					Location:         "container",
					Declared:         true,
					BeforeConnection: true,
				},
				{
					Name:             "postAttachCommand",
					Location:         "container",
					Declared:         true,
					BeforeConnection: false,
				},
			})
		})
	}
}

func renderAttachPlan(t *testing.T, dir, format string) []byte {
	t.Helper()
	var out bytes.Buffer
	c := newPlanCmd(&flags.GlobalFlags{ResultFormat: format})
	c.SetOut(&out)
	c.SetArgs([]string{dir})
	require.NoError(t, c.Execute())
	return out.Bytes()
}

func TestPlanFolderInputs(t *testing.T) {
	const missing = "missing"
	const emptyFolder = "nonempty folder"
	for _, tc := range []struct {
		name    string
		args    []string
		message string
	}{
		{missing, nil, emptyFolder},
		{"empty argument", []string{""}, emptyFolder},
		{"empty flag", []string{"--workspace-folder="}, emptyFolder},
		{"both", []string{missing, "--workspace-folder", missing}, "not both"},
		{"both empty flag", []string{missing, "--workspace-folder="}, "not both"},
		{"multiple", []string{"one", "two"}, "exactly one folder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newPlanCmd(&flags.GlobalFlags{})
			c.SetArgs(tc.args)
			require.ErrorContains(t, c.Execute(), tc.message)
		})
	}
}

func TestStartupPlanAllCapabilitiesAndHostBoundary(t *testing.T) {
	plan, err := loadStartupPlan(
		t,
		`{"capAdd":["ALL","CHOWN DAC_OVERRIDE"],"waitFor":"initializeCommand"}`,
	)
	require.NoError(t, err)
	require.Equal(t, []string{"ALL", "unknown"}, plan.Capabilities)
	require.True(t, plan.Lifecycle[0].BeforeConnection)
	require.False(t, plan.Lifecycle[1].BeforeConnection)
}

func TestStartupPlanRejectsUnknownBoundary(t *testing.T) {
	_, err := loadStartupPlan(t, `{"waitFor":"unknownCommand"}`)
	require.EqualError(t, err, "invalid waitFor")
}

func TestStartupPlanRejectsUnsafeInputs(t *testing.T) {
	for _, input := range []string{
		`{"extends":"ghcr.io/a/b"}`, `{"extends":"${localEnv:SECRET}"}`,
		`{"hostRequirements":{"memory":"private"}}`, `{ invalid }`,
	} {
		_, err := loadStartupPlan(t, input)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "SECRET")
	}
}

func TestStartupPlanSourceAndDefaultBoundary(t *testing.T) {
	for _, tc := range []struct{ input, source string }{
		{`{"build":{"dockerfile":"Dockerfile"}}`, "dockerfile"},
		{`{"dockerComposeFile":"compose.yml"}`, "compose"},
		{`{}`, "unspecified"},
	} {
		plan, err := loadStartupPlan(t, tc.input)
		require.NoError(t, err)
		require.Equal(t, tc.source, plan.Source)
		require.Equal(t, "updateContentCommand", plan.WaitFor)
		require.True(t, plan.Lifecycle[2].BeforeConnection)
		require.False(t, plan.Lifecycle[3].BeforeConnection)
	}
}

func loadStartupPlan(t *testing.T, content string) (StartupPlan, error) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(content), 0o600),
	)
	return PlanStartup(dir, "")
}
