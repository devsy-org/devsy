package feature

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/moby/buildkit/frontend/dockerfile/instructions"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"github.com/moby/buildkit/frontend/dockerfile/shell"
	"github.com/stretchr/testify/require"
)

func TestFeatureContainerEnvPreservesValuesInDockerfile(t *testing.T) {
	const basePath = "/usr/bin:/bin"
	feature := &config.FeatureSet{Config: &config.FeatureConfig{ContainerEnv: map[string]string{
		"JAVA_TOOL_OPTIONS": `-Dfile.encoding=UTF-8 -Duser.timezone="UTC"`,
		"MAVEN_HOME":        `C:\Program Files\Maven`,
		"PATH":              `/opt/tools/bin:${PATH}`,
	}}}
	parsed, err := parser.Parse(strings.NewReader(generateContainerEnvs(feature)))
	require.NoError(t, err)
	lex := shell.NewLex(parsed.EscapeToken)
	env := shell.EnvsFromSlice([]string{"PATH=" + basePath})
	got := make(map[string]string, len(feature.Config.ContainerEnv))
	for _, node := range parsed.AST.Children {
		instruction, err := instructions.ParseInstruction(node)
		require.NoError(t, err)
		cmd := instruction.(*instructions.EnvCommand)
		require.NoError(t, cmd.Expand(func(s string) (string, error) {
			value, _, err := lex.ProcessWord(s, env)
			return value, err
		}))
		for _, pair := range cmd.Env {
			got[pair.Key] = pair.Value
		}
	}
	require.Equal(t, map[string]string{
		"JAVA_TOOL_OPTIONS": feature.Config.ContainerEnv["JAVA_TOOL_OPTIONS"],
		"MAVEN_HOME":        feature.Config.ContainerEnv["MAVEN_HOME"],
		"PATH":              "/opt/tools/bin:" + basePath,
	}, got)
}
