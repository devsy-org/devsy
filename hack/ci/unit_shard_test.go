package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

const (
	shardModule = "example.com/devsy"
	shardPkgA   = "pkg/a"
)

type shardSuite struct {
	suite.Suite
}

func TestShardSuite(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(shardSuite))
}

func shardTestPlan(index, count int) shardPlan {
	return shardPlan{
		index:  index,
		count:  count,
		module: shardModule,
		base:   4,
		seconds: map[string]float64{
			"pkg/big":    40,
			"pkg/medium": 20,
			"pkg/small":  10,
		},
	}
}

func shardTestPackages(extra int) []string {
	packages := []string{
		shardModule + "/pkg/big",
		shardModule + "/pkg/medium",
		shardModule + "/pkg/small",
	}
	for i := range extra {
		packages = append(packages, fmt.Sprintf("%s/pkg/p%02d", shardModule, i))
	}
	return packages
}

func (s *shardSuite) TestParseShard() {
	tests := []struct {
		value   string
		want    shardPlan
		wantErr bool
	}{
		{value: ""},
		{value: "1/1", want: shardPlan{index: 1, count: 1}},
		{value: "2/3", want: shardPlan{index: 2, count: 3}},
		{value: "0/2", wantErr: true},
		{value: "3/2", wantErr: true},
		{value: "1/0", wantErr: true},
		{value: "a/2", wantErr: true},
		{value: "2", wantErr: true},
		{value: "1/2/3", wantErr: true},
	}
	for _, tc := range tests {
		got, err := parseShard(tc.value)
		if tc.wantErr {
			s.ErrorIs(err, errInvalidShard, tc.value)
			continue
		}
		s.Require().NoError(err, tc.value)
		s.Equal(tc.want, got, tc.value)
	}
}

func (s *shardSuite) TestPickKeepsEveryPackageOnExactlyOneShard() {
	packages := shardTestPackages(17)
	for count := 2; count <= 4; count++ {
		seen := map[string]int{}
		for index := 1; index <= count; index++ {
			for _, pkg := range shardTestPlan(index, count).pick(packages) {
				seen[pkg]++
			}
		}
		s.Len(seen, len(packages), "shards %d", count)
		for pkg, n := range seen {
			s.Equal(1, n, "%s on %d shards", pkg, count)
		}
	}
}

func (s *shardSuite) TestPickBalancesWeightAndKeepsOrder() {
	packages := shardTestPackages(10)
	first := shardTestPlan(1, 2).pick(packages)
	second := shardTestPlan(2, 2).pick(packages)

	plan := shardTestPlan(1, 2)
	load := func(pkgs []string) float64 {
		total := 0.0
		for _, pkg := range pkgs {
			total += plan.weight(pkg)
		}
		return total
	}
	s.InDelta(load(first), load(second), 4, "loads differ by less than one package")
	s.NotContains(second, shardModule+"/pkg/big", "the heaviest package goes to the first shard")
	s.Equal(first, shardTestPlan(1, 2).pick(packages), "assignment is repeatable")

	order := map[string]int{}
	for i, pkg := range packages {
		order[pkg] = i
	}
	for i := 1; i < len(first); i++ {
		s.Less(order[first[i-1]], order[first[i]], "original order is kept")
	}
}

func (s *shardSuite) TestInactiveShardKeepsEverything() {
	packages := shardTestPackages(3)
	s.Equal(packages, shardPlan{}.pick(packages))
	s.Equal(packages, shardTestPlan(1, 1).pick(packages))
}

func (s *shardSuite) TestRunsStep() {
	fixed := UnitStep{Name: "fixed"}
	discovered := UnitStep{Name: unitPackagesStep, Discover: true}

	s.True(shardPlan{}.runsStep(fixed))
	s.True(shardTestPlan(1, 2).runsStep(fixed))
	s.False(shardTestPlan(2, 2).runsStep(fixed))
	s.True(shardTestPlan(2, 2).runsStep(discovered))
}

func (s *shardSuite) TestValidateWeights() {
	s.NoError(
		UnitTier{
			PackageBaseSeconds: 4,
			PackageSeconds:     map[string]float64{shardPkgA: 1},
		}.validateWeights(),
	)
	s.ErrorIs(UnitTier{PackageBaseSeconds: -1}.validateWeights(), errInvalidWeights)
	s.ErrorIs(
		UnitTier{PackageSeconds: map[string]float64{shardPkgA: -1}}.validateWeights(),
		errInvalidWeights,
	)
	s.ErrorIs(
		UnitTier{PackageSeconds: map[string]float64{"": 1}}.validateWeights(),
		errInvalidWeights,
	)
}

func (s *shardSuite) TestRealManifestShardsLinuxAndMacOS() {
	m, err := LoadManifest()
	s.Require().NoError(err)

	shards := map[string]int{}
	indexes := map[string][]int{}
	for _, e := range unitMatrixEntries(m, selectionOptions{mode: selectionModeFull}) {
		shards[e.Runner] = e.Shards
		indexes[e.Runner] = append(indexes[e.Runner], e.Shard)
		s.LessOrEqual(e.Shard, e.Shards, e.Runner)
	}
	s.Equal(2, shards[raceRunnerMacOS])
	s.Equal(2, shards[raceRunnerLinux])
	s.Equal([]int{1, 2}, indexes[raceRunnerMacOS])
	s.Equal([]int{1, 2}, indexes[raceRunnerLinux])
}

func (s *shardSuite) TestRealManifestWeightsNameRealPackages() {
	m, err := LoadManifest()
	s.Require().NoError(err)
	s.NotEmpty(m.Unit.PackageSeconds)
	for pkg := range m.Unit.PackageSeconds {
		info, statErr := os.Stat(filepath.Join(coverageRepoRoot, filepath.FromSlash(pkg)))
		s.Require().NoError(statErr, "package_seconds names %s, which is not a directory", pkg)
		s.True(info.IsDir(), pkg)
		s.False(strings.HasPrefix(pkg, "/"), pkg)
	}
}

func (s *unitSuite) shardedHarness(index int) *unitHarness {
	h := s.harness(osDarwin, listing(strings.Join([]string{
		"example.com/devsy/pkg/big|" + s.at("pkg/big"),
		"example.com/devsy/pkg/small|" + s.at("pkg/small"),
		"example.com/devsy/pkg/tiny|" + s.at("pkg/tiny"),
	}, "\n")+"\n"))
	plan := shardTestPlan(index, 2)
	plan.module = shardModule
	h.runner.shard = plan
	return h
}

func (s *unitSuite) TestEmptyDiscoveredShardRunsNoTests() {
	h := s.harness(osDarwin, listing(strings.Join([]string{
		"example.com/devsy/pkg/big|" + s.at("pkg/big"),
		"example.com/devsy/pkg/small|" + s.at("pkg/small"),
	}, "\n")+"\n"))
	plan := shardTestPlan(3, 3)
	plan.module = shardModule
	h.runner.shard = plan

	s.Equal(unitSuccessExitCode, h.runner.runAll([]UnitStep{s.step(unitPackagesStep)}))
	s.Equal([]string{unitGoListCommand}, h.fake.calls)
	s.Contains(h.stdout.String(), "skipped: shard 3/3 has no discovered packages")
}

func (s *unitSuite) TestShardedRunSplitsDiscoveredAndRunsFixedStepsOnce() {
	steps := []UnitStep{s.step(unitPackagesStep), s.step(unitSharedStep)}

	first := s.shardedHarness(1)
	s.Equal(unitSuccessExitCode, first.runner.runAll(steps))
	s.Equal([]string{
		unitGoListCommand,
		"go test -race -short example.com/devsy/pkg/big",
		"go test -count=1 ./e2e/tests/up",
	}, first.fake.calls)

	second := s.shardedHarness(2)
	s.Equal(unitSuccessExitCode, second.runner.runAll(steps))
	s.Equal([]string{
		unitGoListCommand,
		"go test -race -short example.com/devsy/pkg/small example.com/devsy/pkg/tiny",
	}, second.fake.calls)
	s.Contains(second.stdout.String(), "skipped: shard 2/2")
}

func (s *unitSuite) TestSkippedStepsAreNotTimed() {
	second := s.shardedHarness(2)
	second.runner.timing = &timingWriter{}
	clock := time.Unix(0, 0)
	second.runner.now = func() time.Time {
		clock = clock.Add(3 * time.Second)
		return clock
	}

	s.Equal(
		unitSuccessExitCode,
		second.runner.runAll([]UnitStep{s.step(unitPackagesStep), s.step(unitSharedStep)}),
	)

	s.Contains(second.stdout.String(), "step "+unitPackagesStep+" took 3.0 s\n")
	s.NotContains(second.stdout.String(), "step "+unitSharedStep+" took")
	s.Equal([]packageTime{{name: unitPackagesStep, seconds: 3}}, second.runner.timing.steps)

	empty := s.harness(osDarwin, listing("example.com/devsy/pkg/big|"+s.at("pkg/big")+"\n"))
	plan := shardTestPlan(2, 2)
	plan.module = shardModule
	empty.runner.shard = plan
	empty.runner.timing = &timingWriter{}
	empty.runner.now = second.runner.now

	s.Equal(unitSuccessExitCode, empty.runner.runAll([]UnitStep{s.step(unitPackagesStep)}))
	s.NotContains(empty.stdout.String(), " took ")
	s.Empty(empty.runner.timing.steps)
}
