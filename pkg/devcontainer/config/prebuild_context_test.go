package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/dockerfile"
	"github.com/stretchr/testify/require"
)

func prebuildProjectHash(t *testing.T, contextDir, dockerfilePath, content string) string {
	t.Helper()
	parsed, err := dockerfile.Parse(content)
	require.NoError(t, err)

	config := &DevContainerConfig{
		Origin: filepath.Join(filepath.Dir(dockerfilePath), "devcontainer.json"),
	}
	config.Features = map[string]any{"./local": map[string]any{}}

	result, err := CalculatePrebuildHash(PrebuildHashParams{
		Config:            config,
		Architecture:      "amd64",
		ContextPath:       contextDir,
		DockerfilePath:    dockerfilePath,
		DockerfileContent: content,
		BuildInfo:         &ImageBuildInfo{Dockerfile: parsed},
	})
	require.NoError(t, err)
	return result
}

func writeProjectFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestPrebuildHashFollowsWhatTheBuildReads(t *testing.T) {
	const base, readme, gitIndex = "FROM alpine", "README.md", ".git/index"
	cases := []struct {
		name       string
		dockerfile string
		changed    string
		rebuild    bool
	}{
		{"unread file", base, readme, false},
		{"feature lockfile", base, ".devcontainer/devcontainer-lock.json", true},
		{"local feature", base, ".devcontainer/local/install.sh", true},
		{"whole context", "FROM alpine\nCOPY . /src", readme, true},
		{"whole context with git data", base + "\nCOPY . /src", gitIndex, true},
		{"argument copy", base + "\nARG SRC=.git/index\nCOPY $SRC /src", gitIndex, true},
		{"argument add", base + "\nARG SRC=.git/index\nADD $SRC /src", gitIndex, true},
		{"bind mount", base + "\nRUN --mount=target=/src ls /src", gitIndex, true},
		{"unrelated source", base + "\nCOPY README.md /src", gitIndex, false},
		{"another stage", base + "\nCOPY --from=build $SRC /src", gitIndex, false},
		{"copied git data", "FROM alpine\nCOPY .git /src", gitIndex, true},
		{"glob", "FROM alpine\nCOPY pack*.json /src/", "package.json", true},
		{"outside glob", "FROM alpine\nCOPY pack*.json /src/", readme, false},
		{"quoted copy", base + "\nCOPY \"package.json\" /src/", "package.json", true},
		{"quoted add", base + "\nADD 'package.json' /src/", "package.json", true},
		{"local add", base + "\nADD git@local.txt /src/", "git@local.txt", true},
		{"outside quoted source", base + "\nCOPY 'package.json' /src/", readme, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for _, name := range []string{
				".devcontainer/local/install.sh", gitIndex, "package.json", readme,
			} {
				writeProjectFile(t, root, name, "before")
			}

			dockerfilePath := filepath.Join(root, ".devcontainer", "Dockerfile")
			before := prebuildProjectHash(t, root, dockerfilePath, c.dockerfile)
			writeProjectFile(t, root, c.changed, "after")
			after := prebuildProjectHash(t, root, dockerfilePath, c.dockerfile)

			if c.rebuild {
				require.NotEqual(t, before, after)
			} else {
				require.Equal(t, before, after)
			}
		})
	}
}

func TestPrebuildHashRespectsIgnoredGitData(t *testing.T) {
	root := t.TempDir()
	recipe := filepath.Join(root, "Dockerfile")
	writeProjectFile(t, root, "README.md", "included")
	writeProjectFile(t, root, ".dockerignore", ".git\n")
	for _, source := range []string{".", "$SRC"} {
		content := "FROM alpine\nARG SRC=README.md\nCOPY " + source + " /src/"
		writeProjectFile(t, root, ".git/HEAD", "before")
		before := prebuildProjectHash(t, root, recipe, content)
		writeProjectFile(t, root, ".git/HEAD", "after")
		require.Equal(t, before, prebuildProjectHash(t, root, recipe, content))
	}
}

func TestPrebuildHashFeatureDockerfileIgnore(t *testing.T) {
	const recipe = "FROM alpine\nCOPY *.txt /src/"
	const override = ".devcontainer/Dockerfile.dockerignore"
	root := t.TempDir()
	dockerfilePath := filepath.Join(root, ".devcontainer", "Dockerfile")
	writeProjectFile(t, root, "included.txt", "before")
	writeProjectFile(t, root, "excluded.txt", "before")
	writeProjectFile(t, root, ".dockerignore", "excluded.txt")
	legacy := prebuildProjectHash(t, root, dockerfilePath, recipe)
	writeProjectFile(t, root, override, "excluded.txt")
	selected := prebuildProjectHash(t, root, dockerfilePath, recipe)
	require.NotEqual(t, legacy, selected)

	writeProjectFile(t, root, ".dockerignore", "included.txt")
	writeProjectFile(t, root, "excluded.txt", "after")
	require.Equal(t, selected, prebuildProjectHash(t, root, dockerfilePath, recipe))
	writeProjectFile(t, root, "included.txt", "after")
	require.NotEqual(t, selected, prebuildProjectHash(t, root, dockerfilePath, recipe))
}

func TestPrebuildHashHonorsExternalDockerfileIgnoreForSameNamedPayload(t *testing.T) {
	const recipe = "FROM alpine\nCOPY . /src/"
	const dockerfileName = ".devcontainer/Custom.Dockerfile"
	const override = dockerfileName + ".dockerignore"
	const payload = "Custom.Dockerfile.dockerignore"
	root := t.TempDir()
	contextDir := filepath.Join(root, "payload")
	dockerfilePath := filepath.Join(root, filepath.FromSlash(dockerfileName))
	writeProjectFile(t, root, dockerfileName, recipe)
	writeProjectFile(t, root, override, "")
	writeProjectFile(t, contextDir, payload, "before")
	selected := prebuildProjectHash(t, contextDir, dockerfilePath, recipe)

	writeProjectFile(t, root, override, payload+"\n")
	excluded := prebuildProjectHash(t, contextDir, dockerfilePath, recipe)
	require.NotEqual(t, selected, excluded, "excluding the payload must change the prebuild key")

	writeProjectFile(t, contextDir, payload, "after")
	require.Equal(t, excluded, prebuildProjectHash(t, contextDir, dockerfilePath, recipe),
		"editing the ignored payload must preserve the prebuild key")

	writeProjectFile(t, root, override, "")
	restored := prebuildProjectHash(t, contextDir, dockerfilePath, recipe)
	require.NotEqual(t, excluded, restored, "restoring the payload must change the prebuild key")
	require.NotEqual(t, selected, restored, "restored payload must use its new contents")
}

func TestPrebuildHashWildcardIgnoreExceptions(t *testing.T) {
	const dockerfileContent = "FROM alpine\nCOPY . /src"
	root := t.TempDir()
	dockerfilePath := filepath.Join(root, ".devcontainer", "Dockerfile")
	writeProjectFile(t, root, ".dockerignore", "scripts\n!**/alias.sh\n")
	writeProjectFile(t, root, "scripts/nested/alias.sh", "before")
	writeProjectFile(t, root, "scripts/nested/ignored.sh", "before")

	before := prebuildProjectHash(t, root, dockerfilePath, dockerfileContent)
	writeProjectFile(t, root, "scripts/nested/ignored.sh", "after")
	require.Equal(t, before, prebuildProjectHash(t, root, dockerfilePath, dockerfileContent))
	writeProjectFile(t, root, "scripts/nested/alias.sh", "after")
	after := prebuildProjectHash(t, root, dockerfilePath, dockerfileContent)
	require.NotEqual(t, before, after)

	writeProjectFile(t, root, ".dockerignore", "scripts\n!**/alias.sh\nscripts/nested/alias.sh\n")
	reexcluded := prebuildProjectHash(t, root, dockerfilePath, dockerfileContent)
	require.NotEqual(t, after, reexcluded)
	writeProjectFile(t, root, "scripts/nested/alias.sh", "again")
	require.Equal(t, reexcluded, prebuildProjectHash(t, root, dockerfilePath, dockerfileContent))
}

func TestLocalFeatureDirsStayInsideTheProject(t *testing.T) {
	root := t.TempDir()
	devcontainer := filepath.Join(root, ".devcontainer")
	writeProjectFile(t, root, ".devcontainer/inside/install.sh", "x")
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(devcontainer, "link")))

	config := &DevContainerConfig{Origin: filepath.Join(devcontainer, "devcontainer.json")}
	config.Features = map[string]any{
		"./inside": nil, "../sibling": nil, "../../..": nil, "./link": nil,
	}

	require.ElementsMatch(t, []string{
		filepath.Join(devcontainer, "inside"), filepath.Join(root, "sibling"),
	}, localFeatureDirs(config, devcontainer))
}

func TestLocalFeatureDirsFollowDependencies(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, "a/devcontainer-feature.json",
		`{"id":"a","version":"1.0.0","dependsOn":{"./b":{}}}`)
	writeProjectFile(t, root, "b/devcontainer-feature.json",
		`{"id":"b","version":"1.0.0","dependsOn":{"./a":{}}}`)

	config := &DevContainerConfig{Origin: filepath.Join(root, "devcontainer.json")}
	config.Features = map[string]any{"./a": nil}

	require.Equal(t,
		[]string{filepath.Join(root, "a"), filepath.Join(root, "b")},
		localFeatureDirs(config, root))
}
