package main

import (
	"go/build"
	"io/fs"
	"os"
	"path"
	"path/filepath"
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

var (
	raceDarwinContext = raceContext("darwin", "arm64")
	raceLinuxContext  = raceContext("linux", "amd64")
)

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
		{
			"main push drops race on macOS",
			mac,
			selectionOptions{mode: selectionModeFull, event: pushEvent},
			false,
			raceReasonPush,
		},
		{
			"main push keeps race on linux",
			linux,
			selectionOptions{mode: selectionModeFull, event: pushEvent},
			true,
			raceReasonAlways,
		},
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
// would make PRs skip the race detector on exactly the code it exists for. A
// change to a shared file next to probe_darwin.go must run it too, so the
// directory needs its own entry; the generic darwin file name entry is not enough.
func (s *raceSuite) TestMacOSRacePathsCoverDarwinFiles() {
	patterns := s.macRunner().RacePRPaths
	var missed []string
	err := filepath.WalkDir(coverageRepoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != coverageRepoRoot && isNestedModule(p) {
				return filepath.SkipDir
			}
			return skipRaceWalkDir(d.Name())
		}
		rel, relErr := filepath.Rel(coverageRepoRoot, p)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if isDarwinSource(p) && !racePathsCoverSiblings(patterns, rel, goFilesIn(filepath.Dir(p))) {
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

// racePathsCoverSiblings reports whether the patterns match any ordinary Go
// file in the directory of rel. Three probe names keep a pattern that names one
// file or a name prefix from passing, and the files the directory really holds
// catch a partial pattern that happens to match all three probes.
func racePathsCoverSiblings(patterns []string, rel string, existing []string) bool {
	dir := path.Dir(rel)
	names := append([]string{"a.go", "sibling_b.go", "zz_other.go"}, existing...)
	for _, name := range names {
		if !matchesAny([]string{path.Join(dir, name)}, patterns) {
			return false
		}
	}
	return true
}

func isNestedModule(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "go.mod"))
	return err == nil
}

func goFilesIn(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			names = append(names, e.Name())
		}
	}
	return names
}

func (s *raceSuite) TestRacePathsCoverSiblingsNeedsADirectoryEntry() {
	const darwin = "pkg/probe/probe_darwin.go"
	generic := []string{"**/*darwin*.go", selectionGoMod}
	withDir := append([]string{"pkg/probe/*.go"}, generic...)
	files := []string{"probe_darwin.go", "user.go"}

	s.False(racePathsCoverSiblings(generic, darwin, files))
	s.False(racePathsCoverSiblings([]string{"pkg/probe/sibling_a.go"}, darwin, files))
	s.False(racePathsCoverSiblings([]string{"pkg/probe/sibling_*.go"}, darwin, files))
	s.True(racePathsCoverSiblings(withDir, darwin, files))
	s.False(racePathsCoverSiblings(withDir, "pkg/other/other_darwin.go", nil))
	s.True(racePathsCoverSiblings([]string{"pkg/probe/**"}, darwin, files))
}

func (s *raceSuite) TestRacePathsCoverSiblingsRejectsAPartialGlob() {
	const darwin = "pkg/probe/probe_darwin.go"
	partial := []string{"pkg/probe/[a-tz]*.go"}

	s.True(racePathsCoverSiblings(partial, darwin, nil), "the three probes alone cannot tell")
	s.False(racePathsCoverSiblings(partial, darwin, []string{"probe_darwin.go", "user.go"}))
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

// isDarwinSource reports whether the file is compiled on the macOS runner but
// not on the Linux runner, by evaluating its file name and build constraint
// for each platform. Matching names or constraint text would miss files that
// only say !linux.
func isDarwinSource(p string) bool {
	if !strings.HasSuffix(p, ".go") {
		return false
	}
	dir, name := filepath.Split(p)
	onDarwin, err := raceDarwinContext.MatchFile(dir, name)
	if err != nil || !onDarwin {
		return false
	}
	onLinux, err := raceLinuxContext.MatchFile(dir, name)
	return err == nil && !onLinux
}

func raceContext(goos, goarch string) build.Context {
	return build.Context{
		GOOS:        goos,
		GOARCH:      goarch,
		Compiler:    build.Default.Compiler,
		CgoEnabled:  true,
		ReleaseTags: build.Default.ReleaseTags,
	}
}

func (s *raceSuite) TestShardsWithoutRace() {
	m := &Manifest{Unit: UnitTier{Runners: []UnitRunner{{
		Runner:            raceRunnerMacOS,
		RacePRPaths:       []string{"go.mod"},
		Shards:            2,
		ShardsWithoutRace: 1,
	}}}}
	pr := func(file string) selectionOptions {
		return selectionOptions{mode: selectionModePR, changedFiles: []string{file}}
	}

	plain := unitMatrixEntries(m, pr(racePlainSource))
	s.Require().Len(plain, 1)
	s.Equal(1, plain[0].Shards)
	s.False(plain[0].Race)

	raced := unitMatrixEntries(m, pr("go.mod"))
	s.Require().Len(raced, 2)
	s.Equal(2, raced[1].Shard)
	s.True(raced[1].Race)
}
