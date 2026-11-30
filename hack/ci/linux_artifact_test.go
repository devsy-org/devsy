package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	linuxArtifactName = "devsy-linux"
	linuxArm64Binary  = "devsy-linux-arm64"
)

var armRunner = regexp.MustCompile(`(?i)runner:\s*[\w.-]*arm`)

type pipelineFile struct {
	Jobs map[string]pipelineJob `yaml:"jobs"`
}

type pipelineJob struct {
	RunsOn any            `yaml:"runs-on"`
	Steps  []pipelineStep `yaml:"steps"`
}

type pipelineStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	With map[string]string `yaml:"with"`
}

func parsePipeline(t *testing.T) pipelineFile {
	t.Helper()
	raw, err := readWorkflow()
	require.NoError(t, err)
	var wf pipelineFile
	require.NoError(t, yaml.Unmarshal([]byte(raw), &wf))
	return wf
}

func downloadsLinuxArtifact(step pipelineStep) bool {
	if !strings.HasPrefix(step.Uses, "actions/download-artifact@") {
		return false
	}
	return strings.HasPrefix(step.With["pattern"], linuxArtifactName) ||
		strings.HasPrefix(step.With["name"], linuxArtifactName)
}

// The Linux CLI build keeps one goreleaser target, so the devsy-linux
// artifact holds amd64 only. A job that needs arm64 must change the build first.
func TestLinuxCLIArtifactIsAmd64Only(t *testing.T) {
	t.Parallel()
	raw, err := readWorkflow()
	require.NoError(t, err)
	require.Contains(t, raw, "'--single-target'")
	require.NotContains(t, raw, linuxArm64Binary)

	suites, err := os.ReadFile("suites.yaml")
	require.NoError(t, err)
	require.False(t, armRunner.Match(suites), "suites.yaml names an arm runner")
}

func TestJobsDownloadingLinuxCLIRunOnAmd64(t *testing.T) {
	t.Parallel()
	for name, job := range parsePipeline(t).Jobs {
		for _, step := range job.Steps {
			if !downloadsLinuxArtifact(step) {
				continue
			}
			runsOn, _ := job.RunsOn.(string)
			require.NotContains(t, strings.ToLower(runsOn), "arm",
				"job %s downloads %s on an arm runner", name, linuxArtifactName)
		}
	}
}

func TestE2ESourcesDoNotReadLinuxArm64CLI(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "e2e")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || filepath.Ext(path) != ".go" {
			return walkErr
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		require.NotContains(t, string(body), linuxArm64Binary, path)
		return nil
	})
	require.NoError(t, err)
}
