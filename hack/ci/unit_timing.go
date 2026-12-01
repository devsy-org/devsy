package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	summaryFileEnv       = "GITHUB_STEP_SUMMARY"
	slowestPackagesShown = 15
)

var goTestResultLine = regexp.MustCompile(`^(?:ok|FAIL)\s+(\S+)\s+([0-9.]+)s`)

type packageTime struct {
	name    string
	seconds float64
}

// timingWriter passes output through and records the time that `go test`
// reports for each package, so the job can publish where the minutes went.
type timingWriter struct {
	out     io.Writer
	pending []byte
	times   []packageTime
	steps   []packageTime
}

func newTimingWriter(out io.Writer) *timingWriter {
	return &timingWriter{out: out}
}

func (t *timingWriter) Write(p []byte) (int, error) {
	t.pending = append(t.pending, p...)
	for {
		line, rest, found := bytes.Cut(t.pending, []byte("\n"))
		if !found {
			break
		}
		t.record(string(line))
		t.pending = rest
	}
	return t.out.Write(p)
}

// addStep records how long a step ran. A nil writer ignores it.
func (t *timingWriter) addStep(name string, elapsed time.Duration) {
	if t != nil {
		t.steps = append(t.steps, packageTime{name: name, seconds: elapsed.Seconds()})
	}
}

func (t *timingWriter) record(line string) {
	m := goTestResultLine.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
	if m == nil {
		return
	}
	if seconds, err := strconv.ParseFloat(m[2], 64); err == nil {
		t.times = append(t.times, packageTime{name: m[1], seconds: seconds})
	}
}

// writeSummary appends the slowest packages to the job summary. A failure to
// write it is reported but never fails the tests.
func (t *timingWriter) writeSummary(u unitRunner) {
	path := u.env(summaryFileEnv)
	if path == "" || len(t.times)+len(t.steps) == 0 {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		_, _ = fmt.Fprintf(u.stderr, "unit: write timing summary: %v\n", err)
		return
	}
	defer func() { _ = file.Close() }()
	if _, err := io.WriteString(file, t.summary(u.shard)); err != nil {
		_, _ = fmt.Fprintf(u.stderr, "unit: write timing summary: %v\n", err)
	}
}

func (t *timingWriter) summary(shard shardPlan) string {
	times := slices.Clone(t.times)
	slices.SortStableFunc(times, func(a, b packageTime) int {
		switch {
		case a.seconds > b.seconds:
			return -1
		case a.seconds < b.seconds:
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	total := 0.0
	for _, pt := range times {
		total += pt.seconds
	}
	var b strings.Builder
	title := "Unit test package times"
	if shard.active() {
		title += fmt.Sprintf(" (shard %d/%d)", shard.index, shard.count)
	}
	fmt.Fprintf(
		&b, "### %s\n\n%d packages, %.0f s of test time in total. Slowest:\n\n",
		title, len(times), total,
	)
	b.WriteString("| Package | Seconds |\n| --- | ---: |\n")
	for _, pt := range times[:min(len(times), slowestPackagesShown)] {
		fmt.Fprintf(
			&b,
			"| %s | %.1f |\n",
			strings.TrimPrefix(pt.name, shard.module+"/"),
			pt.seconds,
		)
	}
	b.WriteString("\n")
	t.writeStepTable(&b, shard)
	return b.String()
}

func (t *timingWriter) writeStepTable(b *strings.Builder, shard shardPlan) {
	if len(t.steps) == 0 {
		return
	}
	title := "Unit test step times"
	if shard.active() {
		title += fmt.Sprintf(" (shard %d/%d)", shard.index, shard.count)
	}
	fmt.Fprintf(b, "### %s\n\n| Step | Seconds |\n| --- | ---: |\n", title)
	for _, st := range t.steps {
		fmt.Fprintf(b, "| %s | %.1f |\n", st.name, st.seconds)
	}
	b.WriteString("\n")
}
