package provider

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var containerWorkspaceInfoPaths = []string{
	"ide.name",
	"ide.options",
	"cliOptions.lifecycleTerminal.protocolVersion",
	"cliOptions.lifecycleTerminal.nonce",
	"cliOptions.lifecycleTerminal.context",
	"cliOptions.lifecycleTerminal.workspaceUid",
	"cliOptions.workspaceEnv",
	"cliOptions.terminalSecretEnvNames",
	"cliOptions.skipPostCreate",
	"cliOptions.skipPostStart",
	"cliOptions.skipPostAttach",
	"cliOptions.skipNonBlockingCommands",
	"cliOptions.waitFor",
	"cliOptions.recreate",
	"cliOptions.reset",
	"cliOptions.disableDaemon",
	"cliOptions.gitCloneStrategy",
	"cliOptions.gitCloneRecursive",
	"cliOptions.gitLFSMode",
	"cliOptions.strictHostKeyChecking",
	"dockerless.disabled",
	"dockerless.image",
	"dockerless.ignorePaths",
	"dockerless.registryCache",
	"dockerless.disableDockerCredentials",
	"containerInactivityTimeout",
	"stopOnIdle",
	"lifecycleOwner",
	"source.gitRepository",
	"source.gitBranch",
	"source.gitCommit",
	"source.gitPRReference",
	"source.gitSubDir",
	"source.snapshot",
	"pullFromInsideContainer",
	"agent.local",
	"setupRun.runId",
	"setupRun.parentProducerId",
	"setupRun.context",
	"setupRun.workspaceUid",
	"setupRun.workspaceId",
}

func TestContainerWorkspaceInfoContract(t *testing.T) {
	paths := jsonPaths(reflect.TypeFor[ContainerWorkspaceInfo](), "")
	require.ElementsMatch(t, containerWorkspaceInfoPaths, paths,
		"a workspace can read everything listed here: add a field only if the workspace needs it "+
			"and it holds nothing that must stay on the host")
}

func TestNewContainerOptionsCopiesEveryField(t *testing.T) {
	var source CLIOptions
	fill(reflect.ValueOf(&source).Elem())

	copied := reflect.ValueOf(NewContainerOptions(source))
	for i := range copied.NumField() {
		require.False(t, copied.Field(i).IsZero(), "%s is not copied", copied.Type().Field(i).Name)
	}
}

func TestContainerSourceRoundTrip(t *testing.T) {
	var source WorkspaceSource
	fill(reflect.ValueOf(&source).Elem())

	got := NewContainerSource(source).WorkspaceSource()
	source.LocalFolder, source.Image, source.Container = "", "", ""
	require.Equal(t, source, got)
}

func fill(value reflect.Value) {
	for _, field := range value.Fields() {
		switch field.Kind() { //nolint:exhaustive // only the kinds CLIOptions uses
		case reflect.String:
			field.SetString("true")
		case reflect.Int:
			field.SetInt(1)
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Slice:
			field.Set(reflect.MakeSlice(field.Type(), 1, 1))
		case reflect.Pointer:
			field.Set(reflect.New(field.Type().Elem()))
		}
	}
}

func jsonPaths(typ reflect.Type, prefix string) []string {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	var paths []string
	for field := range typ.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		elem := field.Type
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		if elem.Kind() == reflect.Struct {
			paths = append(paths, jsonPaths(elem, prefix+name+".")...)
			continue
		}
		paths = append(paths, prefix+name)
	}
	return paths
}
