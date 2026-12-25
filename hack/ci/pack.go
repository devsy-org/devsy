package main

import (
	"fmt"
	"slices"
	"strings"
)

const (
	defaultSuiteSeconds  = 120
	maxPackedJobMinutes  = 90
	suiteListSeparator   = ","
	titleSuitesSeparator = ", "
)

type jobSetup struct {
	group, runner, installPodman, runtime string
	privileged, installKind, secret       bool
	performanceCapture                    bool
	dedicated                             string
}

func setupOf(s Suite) jobSetup {
	setup := jobSetup{
		group:              s.Group,
		runner:             s.Runner,
		installPodman:      s.InstallPodman,
		runtime:            s.Runtime,
		privileged:         s.Resolved,
		installKind:        s.OS() == osLinux && s.InstallKind,
		secret:             s.RequiresSecret,
		performanceCapture: s.PerformanceCapture,
	}
	if len(s.HostSetup) > 0 {
		setup.dedicated = s.Label
	}
	return setup
}

type packedJob struct {
	setup   jobSetup
	suites  []Suite
	seconds int
}

func suiteSeconds(s Suite) int {
	if s.Seconds > 0 {
		return s.Seconds
	}
	return defaultSuiteSeconds
}

func packSuites(suites []Suite, budget int) []packedJob {
	ordered := slices.Clone(suites)
	slices.SortStableFunc(
		ordered,
		func(a, b Suite) int { return suiteSeconds(b) - suiteSeconds(a) },
	)
	var jobs []packedJob
	for _, s := range ordered {
		setup := setupOf(s)
		at := slices.IndexFunc(jobs, func(j packedJob) bool {
			return j.setup == setup && j.seconds+suiteSeconds(s) <= budget
		})
		if at < 0 {
			jobs = append(jobs, packedJob{setup: setup})
			at = len(jobs) - 1
		}
		jobs[at].suites = append(jobs[at].suites, s)
		jobs[at].seconds += suiteSeconds(s)
	}
	slices.SortStableFunc(jobs, func(a, b packedJob) int { return b.seconds - a.seconds })
	return jobs
}

func newJobEntry(job packedJob) matrixEntry {
	first := job.suites[0]
	entry := newMatrixEntry(first)
	if len(job.suites) == 1 {
		return entry
	}
	labels := make([]string, 0, len(job.suites))
	limit, sum := 0, 0
	for _, s := range job.suites {
		labels = append(labels, s.Label)
		limit = max(limit, s.JobTimeoutMinutes)
		sum += s.JobTimeoutMinutes
		addSetup(&entry, newMatrixEntry(s))
	}
	entry.JobTimeoutMinutes = max(limit, min(sum, maxPackedJobMinutes))
	entry.Labels = strings.Join(labels, suiteListSeparator)
	entry.Title = jobTitle(first, labels)
	return entry
}

func addSetup(entry *matrixEntry, other matrixEntry) {
	entry.FreeDiskSpace = entry.FreeDiskSpace || other.FreeDiskSpace
	entry.SetupKindLinux = entry.SetupKindLinux || other.SetupKindLinux
	entry.SetupKindWindows = entry.SetupKindWindows || other.SetupKindWindows
	entry.SetupPodmanWindows = entry.SetupPodmanWindows || other.SetupPodmanWindows
	entry.NeedsPodmanHelper = entry.NeedsPodmanHelper || other.NeedsPodmanHelper
	entry.GHFixtureLinux = entry.GHFixtureLinux || other.GHFixtureLinux
	entry.InstallKind = entry.InstallKind || other.InstallKind
}

func jobTitle(first Suite, labels []string) string {
	mode := ""
	if first.InstallPodman != "" {
		mode = " (" + first.InstallPodman + ")"
	}
	return fmt.Sprintf(
		"Test%s on %s: %s", mode, first.Runner, strings.Join(labels, titleSuitesSeparator),
	)
}

func knownSuite(label string) bool {
	m, err := LoadManifest()
	return err == nil && slices.ContainsFunc(m.E2E.Suites, func(s Suite) bool {
		return s.Label == label
	})
}
