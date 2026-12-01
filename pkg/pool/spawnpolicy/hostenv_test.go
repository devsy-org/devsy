package spawnpolicy

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	refLocal   = "${localEnv:TOKEN}"
	refEnv     = "${env:TOKEN}"
	refMixed   = "x-${LocalENV:TOKEN}-y"
	fieldBuild = "build.context"
	fieldFile  = "build.dockerfile"
	ctxOutside = "../secrets"
)

func refCase(name string, s Settings, field string) checkCase {
	return checkCase{name: name, s: s, reason: ReasonHostEnvRef, field: field}
}

func buildCase(name string, s Settings, field string) checkCase {
	return checkCase{name: name, s: s, reason: ReasonBuild, field: field}
}

var hostEnvCases = []checkCase{
	{name: "container variable allowed", s: Settings{ContainerEnv: map[string]string{
		"A": "${containerEnv:HOME}", "B": "${localWorkspaceFolder}",
	}}},
	refCase(
		"containerEnv value",
		Settings{ContainerEnv: map[string]string{"A": refLocal}},
		fieldCEnv,
	),
	refCase("remoteEnv env form", Settings{RemoteEnv: map[string]string{"A": refEnv}}, fieldREnv),
	refCase(
		"mixed case inside text",
		Settings{ContainerEnv: map[string]string{"A": refMixed}},
		fieldCEnv,
	),
	refCase("env key", Settings{ContainerEnv: map[string]string{refLocal: "v"}}, fieldCEnv),
	refCase(
		"runArgs value",
		Settings{RunArgs: []string{"--init", "--hostname=" + refEnv}},
		"runArgs[1]",
	),
	refCase("build context", Settings{BuildContext: refEnv}, fieldBuild),
	refCase("dockerfile", Settings{BuildDockerfile: refLocal}, fieldFile),
	refCase("legacy context", Settings{LegacyContext: refLocal}, "context"),
	refCase("legacy dockerFile", Settings{LegacyDockerfile: refEnv}, "dockerFile"),
}

func TestHostEnvReferences(t *testing.T) {
	runCases(t, hostEnvCases)
}

var buildPathCases = []checkCase{
	{name: "relative context", s: Settings{BuildContext: ".", BuildDockerfile: "Dockerfile"}},
	{
		name: "nested relative",
		s:    Settings{BuildContext: "sub/dir", BuildDockerfile: "sub/Dockerfile"},
	},
	{name: "dots in names", s: Settings{BuildContext: "a..b", BuildDockerfile: "v1.2/Dockerfile"}},
	{name: "empty", s: Settings{}},
	buildCase("absolute context", Settings{BuildContext: "/etc"}, fieldBuild),
	buildCase("absolute dockerfile", Settings{BuildDockerfile: "/etc/Dockerfile"}, fieldFile),
	buildCase("parent context", Settings{BuildContext: ctxOutside}, fieldBuild),
	buildCase("bare parent", Settings{BuildContext: ".."}, fieldBuild),
	buildCase("embedded parent", Settings{BuildContext: "a/../../b"}, fieldBuild),
	buildCase("backslash parent", Settings{BuildDockerfile: "a\\..\\b"}, fieldFile),
	buildCase("backslash absolute", Settings{BuildContext: "\\\\host\\share"}, fieldBuild),
	buildCase("drive letter", Settings{BuildContext: "C:/src"}, fieldBuild),
	buildCase("remote context", Settings{BuildContext: "https://example.test/x.git"}, fieldBuild),
	buildCase("legacy context", Settings{LegacyContext: "/"}, "context"),
	buildCase("legacy dockerFile", Settings{LegacyDockerfile: "/etc/passwd"}, "dockerFile"),
	buildCase("legacy parent", Settings{LegacyContext: ctxOutside}, "context"),
	{
		name: "legacy relative",
		s:    Settings{LegacyContext: "sub", LegacyDockerfile: "sub/Dockerfile"},
	},
	buildCase("git context", Settings{BuildContext: "git://example.test/x.git"}, fieldBuild),
}

func TestBuildPaths(t *testing.T) {
	runCases(t, buildPathCases)
}

var mountRefCases = []checkCase{
	refCase("workspaceMount target", Settings{
		WorkspaceMount: "type=volume,source=v,target=/w/" + refLocal,
	}, "workspaceMount"),
	refCase("mount target", Settings{
		Mounts: []Mount{{Type: "volume", Source: "v", Target: "/w/" + refLocal}},
	}, "mounts[0]"),
	refCase("mount extra key", Settings{
		Mounts: []Mount{
			{Type: "volume", Source: "v", Target: "/w", Other: []string{"dst=/x" + refEnv}},
		},
	},
		"mounts[0]"),
	{
		name: "invalid source keeps the mount reason", s: Settings{
			Mounts: []Mount{{Type: "bind", Source: refLocal, Target: "/w"}},
		},
		reason: ReasonMount, field: "mounts[0]",
	},
}

func TestHostEnvReferencesInMounts(t *testing.T) {
	runCases(t, mountRefCases)
}

func obj(k string, v any) map[string]any { return map[string]any{k: v} }

var rawRefDocs = map[string]any{
	"command":      obj("postCreateCommand", "echo "+refLocal),
	"nested list":  obj("features", obj("x", obj("v", []any{refEnv}))),
	"key":          obj("customizations", obj(refLocal, 1)),
	"top level":    refMixed,
	"image":        obj("image", refLocal),
	"list element": []any{"a", obj("b", refEnv)},
}

func TestCheckRawScansTypedValues(t *testing.T) {
	s := refLocal
	for name, doc := range map[string]any{
		"string map":   map[string]string{"a": refLocal},
		"string list":  []string{"x", refEnv},
		"pointer":      &s,
		"nested typed": map[string]any{"a": []string{refLocal}},
		"raw message":  json.RawMessage(`{"a":"` + refLocal + `"}`),
		"unencodable":  map[string]any{"a": make(chan int)},
	} {
		require.Error(t, CheckRaw(doc), name)
	}
	require.NoError(t, CheckRaw(map[string]string{"a": "plain"}))
	require.NoError(t, CheckRaw(json.Number("7")))
	require.NoError(t, CheckRaw(true))
}

func TestCheckRaw(t *testing.T) {
	clean := obj("image", "alpine")
	clean["postCreateCommand"] = []any{"echo", "${containerEnv:HOME}"}
	require.NoError(t, CheckRaw(clean))
	require.NoError(t, CheckRaw(nil))
	for name, doc := range rawRefDocs {
		err := CheckRaw(doc)
		var refusal *Refusal
		require.ErrorAs(t, err, &refusal, name)
		assert.Equal(t, ReasonHostEnvRef, refusal.Reason, name)
		assert.NotContains(t, err.Error(), "TOKEN", name)
	}
}

func TestHostEnvRefusalNeverEchoesValues(t *testing.T) {
	err := Check(Settings{ContainerEnv: map[string]string{"A": refLocal + leakProbe}})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), leakProbe)
	assert.NotContains(t, err.Error(), "TOKEN")
	err = Check(Settings{BuildContext: ctxOutside + leakProbe})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), leakProbe)
}

func TestCheckRawRefusesCyclicValues(t *testing.T) {
	doc := make(map[string]any)
	doc["cycle"] = []any{doc}
	var refusal *Refusal
	require.ErrorAs(t, CheckRaw(doc), &refusal)
	assert.Equal(t, ReasonConfigDepth, refusal.Reason)
}
