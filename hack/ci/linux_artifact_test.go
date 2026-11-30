package main

import (
	"fmt"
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
	matrixCLIArtifact = "devsy-${{ matrix.os }}"
)

var (
	armRunner = regexp.MustCompile(`(?i)runner:\s*[\w.-]*arm`)
	armLabel  = regexp.MustCompile(`(?i)(^|[^a-z])arm(64)?([^a-z0-9]|$)`)
)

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

// The per-OS CLI download can resolve to devsy-linux, so it counts too.
func downloadsLinuxCLI(step pipelineStep) bool {
	if !strings.HasPrefix(step.Uses, "actions/download-artifact@") {
		return false
	}
	for _, key := range []string{"pattern", "name"} {
		value := step.With[key]
		if strings.HasPrefix(value, linuxArtifactName) || value == matrixCLIArtifact {
			return true
		}
	}
	return false
}

func hasArmLabel(runsOn any) bool {
	return armLabel.MatchString(fmt.Sprint(runsOn))
}

func linuxCLIDownloaders(wf pipelineFile) map[string]pipelineJob {
	found := map[string]pipelineJob{}
	for name, job := range wf.Jobs {
		for _, step := range job.Steps {
			if downloadsLinuxCLI(step) {
				found[name] = job
			}
		}
	}
	return found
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
	downloaders := linuxCLIDownloaders(parsePipeline(t))
	require.NotEmpty(t, downloaders, "the guard found no job that downloads the Linux CLI")
	for name, job := range downloaders {
		require.False(t, hasArmLabel(job.RunsOn),
			"job %s downloads %s on an arm runner: %v", name, linuxArtifactName, job.RunsOn)
	}
}

func TestLinuxCLIGuardSeesTheExistingDownloads(t *testing.T) {
	t.Parallel()
	var literal, matrix bool
	for _, job := range linuxCLIDownloaders(parsePipeline(t)) {
		for _, step := range job.Steps {
			literal = literal || step.With["pattern"] == linuxArtifactName
			matrix = matrix || step.With["pattern"] == matrixCLIArtifact
		}
	}
	require.True(t, literal, "the Windows download of devsy-linux is not seen")
	require.True(t, matrix, "the per-OS CLI download is not seen")
}

func TestArmLabelDetection(t *testing.T) {
	t.Parallel()
	for _, runsOn := range []any{
		"ubuntu-24.04-arm",
		[]any{"ubuntu-24.04-arm"},
		[]any{"self-hosted", "linux", "ARM64"},
		map[string]any{"group": "arm-runners"},
	} {
		require.True(t, hasArmLabel(runsOn), "%v", runsOn)
	}
	for _, runsOn := range []any{
		matrixUbuntuRunner,
		matrixWindowsRunner,
		"${{ matrix.runner }}",
		[]any{raceRunnerMacOS},
	} {
		require.False(t, hasArmLabel(runsOn), "%v", runsOn)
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
