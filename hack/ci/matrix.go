package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const (
	matrixUnitGroup     = "unit"
	matrixBuildGroup    = "build"
	matrixUbuntuRunner  = "ubuntu-latest"
	matrixWindowsRunner = "windows-latest"
	pushEvent           = "push"
)

// matrixGroupNames lists the job groups in the order `ci matrix` prints them.
var matrixGroupNames = []string{
	matrixUnitGroup,
	matrixBuildGroup,
	groupUnprivileged,
	groupIntegration,
	groupMicrosandbox,
}

var (
	errUnknownMatrixGroup = errors.New("unknown matrix group")
	errUnknownMatrixMode  = errors.New("unknown matrix mode")
	errUnknownSuite       = errors.New("unknown e2e suite")
)

// matrixDoc is the GitHub Actions matrix object.
type matrixDoc struct {
	Include any `json:"include"`
}

// matrixUnitEntry is one unit-test runner with the GOOS its steps run as.
type matrixUnitEntry struct {
	UnitRunner
	OS                 string `json:"os"`
	TestTimeoutMinutes int    `json:"test_timeout_minutes"`
	Race               bool   `json:"race"`
	RaceReason         string `json:"race_reason"`
	Shard              int    `json:"shard"`
	Shards             int    `json:"shards"`
}

const (
	raceReasonAlways = "race detector on for every run of this runner"
	raceReasonFull   = "race detector on: not a pull request run, or the changed files are unknown"
	raceReasonPaths  = "race detector on: the pull request changes a path listed in race_pr_paths"
	raceReasonPush   = "race detector off: a main push repeats what its pull request tested. " +
		"Tests still run in full, and the nightly and manual runs use the race detector"
	raceReasonSkip = "race detector off: this pull request changes no path listed in " +
		"race_pr_paths (hack/ci/suites.yaml). Tests still run in full. The race detector " +
		"runs on every nightly and manual run, and on a pull request that changes a " +
		"darwin file, go.mod, hack/ci or the workflow"
)

// unitRace decides whether a unit runner uses the race detector and says why.
func unitRace(r UnitRunner, opts selectionOptions) (bool, string) {
	switch {
	case len(r.RacePRPaths) == 0:
		return true, raceReasonAlways
	case opts.event == pushEvent:
		return false, raceReasonPush
	case opts.mode != selectionModePR || len(opts.changedFiles) == 0:
		return true, raceReasonFull
	case matchesAny(opts.changedFiles, r.RacePRPaths):
		return true, raceReasonPaths
	default:
		return false, raceReasonSkip
	}
}

// matrixBuildEntry is one CLI build job. Every build runs on Linux and cross
// compiles for OS, since all targets build with CGO disabled.
type matrixBuildEntry struct {
	Runner            string `json:"runner"`
	OS                string `json:"os"`
	JobTimeoutMinutes int    `json:"job_timeout_minutes,omitempty"`
	BuildMicrosandbox bool   `json:"build_microsandbox"`
}

func newBuildEntry(osName string, timeoutMinutes int, microsandbox bool) matrixBuildEntry {
	return matrixBuildEntry{
		Runner:            matrixUbuntuRunner,
		OS:                osName,
		JobTimeoutMinutes: timeoutMinutes,
		BuildMicrosandbox: microsandbox,
	}
}

// matrixEntry is one e2e suite as a job of the workflow matrix.
type matrixEntry struct {
	Name               string `json:"name"`
	Labels             string `json:"labels"`
	Title              string `json:"title"`
	Runner             string `json:"runner"`
	OS                 string `json:"os"`
	Privileged         bool   `json:"privileged"`
	TestTimeout        string `json:"test_timeout"`
	JobTimeoutMinutes  int    `json:"job_timeout_minutes"`
	FlakeAttempts      int    `json:"flake_attempts"`
	FreeDiskSpace      bool   `json:"free_disk_space"`
	InstallKind        bool   `json:"install_kind"`
	PodmanMode         string `json:"podman_mode"`
	RequiresSecret     bool   `json:"requires_secret"`
	ExpectedSpecCount  int    `json:"expected_spec_count"`
	ProviderMode       string `json:"provider_mode"`
	PerformanceCapture bool   `json:"performance_capture"`
	Runtime            string `json:"runtime"`
	SetupDockerWSL     bool   `json:"setup_docker_wsl"`
	SetupKindLinux     bool   `json:"setup_kind_linux"`
	SetupKindWindows   bool   `json:"setup_kind_windows"`
	SetupPodmanLinux   bool   `json:"setup_podman_linux"`
	SetupPodmanWindows bool   `json:"setup_podman_windows"`
	NeedsPodmanHelper  bool   `json:"needs_podman_helper"`
	GHFixtureLinux     bool   `json:"ghfixture_linux"`
}

// matrixCLI prints the job matrices for the PR workflow.
func matrixCLI(args []string, stdout, stderr io.Writer) int {
	return matrixWith(execRunner{}, args, stdout, stderr)
}

func matrixWith(runner commandRunner, args []string, stdout, stderr io.Writer) int {
	group, opts, code := parseMatrixOptions(args, stderr)
	if code >= 0 {
		return code
	}
	m, err := LoadManifest()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci matrix: %v\n", err)
		return 1
	}
	planner := pullPlanner{runner: runner, dir: ".", stderr: stderr}
	opts = planner.widen(context.Background(), m, opts)
	out, err := matrixOutput(m, group, opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci matrix: %v\n", err)
		return matrixFailureCode(err)
	}
	if _, err := io.WriteString(stdout, out); err != nil {
		_, _ = fmt.Fprintf(stderr, "ci matrix: write output: %v\n", err)
		return 1
	}
	return 0
}

// matrixFlags holds the raw command line of `ci matrix`.
type matrixFlags struct {
	group            string
	mode             string
	event            string
	only             string
	changedFilesPath string
	secretAvailable  bool
	pr               pullRequestRef
}

func newMatrixFlagSet(f *matrixFlags, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("matrix", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(
		&f.group,
		"group",
		"",
		"print only this group: unit, build, unprivileged, integration or microsandbox",
	)
	fs.BoolVar(
		&f.secretAvailable, "secret-available", false, "include suites that require a secret",
	)
	fs.StringVar(&f.mode, "mode", selectionModeFull, "suite selection mode: full or pr")
	fs.StringVar(&f.event, "event", "", "GitHub event that started the run")
	fs.StringVar(&f.only, "only", "", "plan only the e2e suite with this label")
	fs.StringVar(
		&f.changedFilesPath,
		"changed-files",
		"",
		"file containing newline-separated changed paths",
	)
	fs.StringVar(
		&f.pr.Repo,
		"repo",
		os.Getenv("GITHUB_REPOSITORY"),
		"owner/name of the pull request's repository",
	)
	fs.StringVar(
		&f.pr.Number,
		"pr-number",
		"",
		"pull request number; the "+fullE2ELabel+" label runs every suite",
	)
	fs.StringVar(
		&f.pr.BaseSHA,
		"base-sha",
		"",
		"commit the pull request is compared with; suites it edits in "+suitesManifestPath+" run",
	)
	return fs
}

func parseMatrixOptions(args []string, stderr io.Writer) (string, selectionOptions, int) {
	var f matrixFlags
	fs := newMatrixFlagSet(&f, stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return "", selectionOptions{}, 0
		}
		return "", selectionOptions{}, 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(
			stderr,
			"ci matrix: unexpected arguments: %s\n",
			strings.Join(fs.Args(), " "),
		)
		return "", selectionOptions{}, 2
	}
	if f.mode != selectionModeFull && f.mode != selectionModePR {
		_, _ = fmt.Fprintf(stderr, "ci matrix: %v: %q\n", errUnknownMatrixMode, f.mode)
		return "", selectionOptions{}, 2
	}
	changedFiles, err := readMatrixChangedFiles(f.changedFilesPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci matrix: read changed files: %v\n", err)
		return "", selectionOptions{}, 1
	}
	if f.only != "" && !knownSuite(f.only) {
		_, _ = fmt.Fprintf(stderr, "ci matrix: %v: %q\n", errUnknownSuite, f.only)
		return "", selectionOptions{}, 2
	}
	return f.group, selectionOptions{
		only:            f.only,
		secretAvailable: f.secretAvailable,
		mode:            f.mode,
		event:           f.event,
		changedFiles:    changedFiles,
		pr:              f.pr,
	}, -1
}

func splitChangedFiles(data, sep string, trimCR bool) []string {
	var files []string
	for name := range strings.SplitSeq(data, sep) {
		if trimCR {
			name = strings.TrimSuffix(name, "\r")
		}
		if name != "" {
			files = append(files, name)
		}
	}
	return files
}

// readMatrixChangedFiles reads one path per line, or NUL-separated paths when
// the file holds a NUL, which is what `git diff -z` writes and the only form
// that keeps names with quotes, tabs or newlines intact.
func readMatrixChangedFiles(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return splitChangedFiles(string(data), "\x00", false), nil
	}
	return splitChangedFiles(string(data), "\n", true), nil
}

// matrixFailureCode maps a matrixOutput error to an exit code.
func matrixFailureCode(err error) int {
	if errors.Is(err, errUnknownMatrixGroup) {
		return 2
	}
	return 1
}

// matrixOutput renders the --group JSON line, or without a group one
// `name=<json>` line per group, each terminated by a newline.
func matrixOutput(m *Manifest, group string, opts selectionOptions) (string, error) {
	if group != "" {
		line, err := matrixGroupJSON(m, group, opts)
		if err != nil {
			return "", err
		}
		return line + "\n", nil
	}
	lines := make([]string, 0, len(matrixGroupNames))
	for _, name := range matrixGroupNames {
		line, err := matrixGroupJSON(m, name, opts)
		if err != nil {
			return "", err
		}
		lines = append(lines, name+"="+line)
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// matrixGroupJSON returns the compact single-line matrix object of a group.
func matrixGroupJSON(m *Manifest, group string, opts selectionOptions) (string, error) {
	include, err := matrixInclude(m, group, opts)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(matrixDoc{Include: include}); err != nil {
		return "", fmt.Errorf("encode %s matrix: %w", group, err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// matrixInclude returns the entries of one group. Entry slices are never nil
// so an empty group encodes as [] rather than null.
func matrixInclude(m *Manifest, group string, opts selectionOptions) (any, error) {
	switch group {
	case matrixUnitGroup:
		return unitMatrixEntries(m, opts), nil
	case matrixBuildGroup:
		return buildMatrixEntries(m, opts), nil
	case groupUnprivileged, groupIntegration, groupMicrosandbox:
		return e2eMatrixEntries(m, group, opts), nil
	default:
		return nil, fmt.Errorf("%w: %q", errUnknownMatrixGroup, group)
	}
}

func unitMatrixEntries(m *Manifest, opts selectionOptions) []matrixUnitEntry {
	entries := make([]matrixUnitEntry, 0, len(m.Unit.Runners))
	for _, r := range m.Unit.Runners {
		if r.skipped(opts.event) {
			continue
		}
		race, reason := unitRace(r, opts)
		shards := max(r.Shards, 1)
		if !race && r.ShardsWithoutRace > 0 {
			shards = r.ShardsWithoutRace
		}
		for shard := 1; shard <= shards; shard++ {
			entries = append(entries, matrixUnitEntry{
				UnitRunner:         r,
				OS:                 Suite{Runner: r.Runner}.OS(),
				TestTimeoutMinutes: r.TimeoutMinutes - r.SaveReserveMinutes,
				Race:               race,
				RaceReason:         reason,
				Shard:              shard,
				Shards:             shards,
			})
		}
	}
	return entries
}

func e2eMatrixEntries(m *Manifest, group string, opts selectionOptions) []matrixEntry {
	suites := selectSuites(m, group, opts)
	if opts.only != "" {
		suites = slices.DeleteFunc(slices.Clone(suites), func(s Suite) bool {
			return s.Label != opts.only
		})
	}
	jobs := packSuites(suites, m.E2E.JobSeconds)
	entries := make([]matrixEntry, 0, len(jobs))
	for _, job := range jobs {
		entries = append(entries, newJobEntry(job))
	}
	return entries
}

func buildsEveryTarget(m *Manifest, opts selectionOptions) bool {
	if opts.mode == "" || opts.mode == selectionModeFull || opts.fullRun {
		return true
	}
	return matchesAny(opts.changedFiles, m.Selection.FullRunPaths) ||
		slices.Contains(opts.changedFiles, ".goreleaser.yml")
}

func buildMatrixEntries(m *Manifest, opts selectionOptions) []matrixBuildEntry {
	if buildsEveryTarget(m, opts) {
		return []matrixBuildEntry{
			newBuildEntry(osLinux, 45, true),
			newBuildEntry(osDarwin, 20, false),
			newBuildEntry(osWindows, 45, false),
		}
	}
	unprivileged := selectSuites(m, groupUnprivileged, opts)
	integration := selectSuites(m, groupIntegration, opts)
	microsandbox := selectSuites(m, groupMicrosandbox, opts)
	entries := make([]matrixBuildEntry, 0, 3)
	if len(unprivileged)+len(integration)+len(microsandbox) > 0 {
		entries = append(entries, newBuildEntry(osLinux, 45, len(microsandbox) > 0))
	}
	if matchesAny(opts.changedFiles, m.Selection.SmokeRunPaths) {
		entries = append(entries, newBuildEntry(osDarwin, 20, false))
	}
	for _, s := range integration {
		if s.OS() == osWindows {
			entries = append(entries, newBuildEntry(osWindows, 45, false))
			break
		}
	}
	return entries
}

// newMatrixEntry maps a resolved suite to its matrix job, including the setup
// steps the workflow must run for it.
func newMatrixEntry(s Suite) matrixEntry {
	osName := s.OS()
	linux := osName == osLinux
	windows := osName == osWindows
	hasPodman := s.InstallPodman != ""
	setupPodmanLinux := linux && hasPodman
	setupPodmanWindows := windows && (s.InstallKind || hasPodman)
	return matrixEntry{
		Name:               s.Label,
		Labels:             s.Label,
		Title:              s.Title(),
		Runner:             s.Runner,
		OS:                 osName,
		Privileged:         s.Resolved,
		TestTimeout:        s.TestTimeout,
		JobTimeoutMinutes:  s.JobTimeoutMinutes,
		FlakeAttempts:      s.FlakeAttempts,
		FreeDiskSpace:      s.FreeDiskSpace,
		InstallKind:        s.InstallKind,
		PodmanMode:         s.InstallPodman,
		RequiresSecret:     s.RequiresSecret,
		ExpectedSpecCount:  s.ExpectedSpecCount,
		ProviderMode:       s.ProviderMode,
		PerformanceCapture: s.PerformanceCapture,
		Runtime:            s.Runtime,
		SetupDockerWSL:     s.Runtime == runtimeDockerWSL,
		SetupKindLinux:     linux && s.InstallKind,
		SetupKindWindows:   windows && s.InstallKind,
		SetupPodmanLinux:   setupPodmanLinux,
		SetupPodmanWindows: setupPodmanWindows,
		NeedsPodmanHelper:  setupPodmanLinux || setupPodmanWindows,
		GHFixtureLinux:     linux && slices.Contains(s.Fixtures, fixtureGHFixtureLinux),
	}
}
