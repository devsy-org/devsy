package main

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
)

const (
	raceRunnerMacOS  = "macos-latest"
	raceRunnerLinux  = "ubuntu-latest"
	raceDarwinSource = "pkg/command/exec_darwin.go"
	racePlainSource  = "pkg/workspace/up.go"
)

var raceDarwinConstraint = regexp.MustCompile(`(^|[^!\w])darwin\b`)

type raceSuite struct {
	suite.Suite
}

func TestRaceSuite(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(raceSuite))
}

func (s *raceSuite) TestUnitRace() {
	mac := UnitRunner{
		Runner:      raceRunnerMacOS,
		RacePRPaths: []string{"**/*darwin*.go", "go.mod", "hack/ci/**"},
	}
	linux := UnitRunner{Runner: raceRunnerLinux}
	pr := func(files ...string) selectionOptions {
		return selectionOptions{mode: selectionModePR, changedFiles: files}
	}
	cases := []struct {
		name   string
		runner UnitRunner
		opts   selectionOptions
		race   bool
		reason string
	}{
		{"linux keeps race on PRs", linux, pr(racePlainSource), true, raceReasonAlways},
		{"pr without darwin changes drops race", mac, pr(racePlainSource), false, raceReasonSkip},
		{
			"darwin file keeps race",
			mac,
			pr(racePlainSource, raceDarwinSource),
			true,
			raceReasonPaths,
		},
		{"go.mod keeps race", mac, pr("go.mod"), true, raceReasonPaths},
		{"hack/ci keeps race", mac, pr("hack/ci/unit.go"), true, raceReasonPaths},
		{"windows path separators", mac, pr(`hack\ci\unit.go`), true, raceReasonPaths},
		{
			"full mode keeps race",
			mac,
			selectionOptions{mode: selectionModeFull, changedFiles: []string{racePlainSource}},
			true,
			raceReasonFull,
		},
		{"unknown changes keep race", mac, pr(), true, raceReasonFull},
		{"zero options keep race", mac, selectionOptions{}, true, raceReasonFull},
	}
	for _, c := range cases {
		race, reason := unitRace(c.runner, c.opts)
		s.Equal(c.race, race, c.name)
		s.Equal(c.reason, reason, c.name)
	}
}

func (s *raceSuite) TestOnlyMacOSDropsRace() {
	m, err := LoadManifest()
	s.Require().NoError(err)
	for _, e := range unitMatrixEntries(m, selectionOptions{
		mode:         selectionModePR,
		changedFiles: []string{racePlainSource},
	}) {
		s.Equal(e.Runner != raceRunnerMacOS, e.Race, e.Runner)
		s.NotEmpty(e.RaceReason, e.Runner)
	}
}

// Footgun: a new darwin-only file in a directory missing from race_pr_paths
// would make PRs skip the race detector on exactly the code it exists for.
func (s *raceSuite) TestMacOSRacePathsCoverDarwinFiles() {
	patterns := s.macRunner().RacePRPaths
	var missed []string
	err := filepath.WalkDir(coverageRepoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return skipRaceWalkDir(d.Name())
		}
		rel, relErr := filepath.Rel(coverageRepoRoot, p)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if isDarwinSource(p) && !matchesAny([]string{rel}, patterns) {
			missed = append(missed, rel)
		}
		return nil
	})
	s.Require().NoError(err)
	s.Empty(
		missed,
		"add the directory of each file to race_pr_paths for macos-latest in hack/ci/suites.yaml",
	)
}

func (s *raceSuite) macRunner() UnitRunner {
	m, err := LoadManifest()
	s.Require().NoError(err)
	for _, r := range m.Unit.Runners {
		if r.Runner == raceRunnerMacOS {
			return r
		}
	}
	s.FailNow("no macOS unit runner in suites.yaml")
	return UnitRunner{}
}

func skipRaceWalkDir(name string) error {
	switch name {
	case ".git", "node_modules", "vendor", "sites":
		return filepath.SkipDir
	}
	return nil
}

func isDarwinSource(p string) bool {
	if !strings.HasSuffix(p, ".go") {
		return false
	}
	if strings.Contains(filepath.Base(p), "darwin") {
		return true
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for i := 0; i < 20 && sc.Scan(); i++ {
		if line := sc.Text(); strings.HasPrefix(line, "//go:build ") {
			return raceDarwinConstraint.MatchString(line)
		}
	}
	return false
}
