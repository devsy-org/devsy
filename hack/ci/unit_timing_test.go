package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

type timingSuite struct {
	suite.Suite
}

func TestTimingSuite(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(timingSuite))
}

func (s *timingSuite) TestWriterRecordsResultLinesAcrossWrites() {
	var out bytes.Buffer
	w := newTimingWriter(&out)
	input := "ok  \texample.com/devsy/pkg/a\t1.50s\n" +
		"?   \texample.com/devsy/pkg/b\t[no test files]\n" +
		"FAIL\texample.com/devsy/pkg/c\t0.25s\n" +
		"ok  \texample.com/devsy/pkg/d\t(cached)\n" +
		"ok  \texample.com/devsy/pkg/e\t3.00s\r\n"

	for i := 0; i < len(input); i += 7 {
		_, err := w.Write([]byte(input[i:min(i+7, len(input))]))
		s.Require().NoError(err)
	}

	s.Equal(input, out.String(), "output passes through unchanged")
	s.Equal([]packageTime{
		{name: "example.com/devsy/pkg/a", seconds: 1.5},
		{name: "example.com/devsy/pkg/c", seconds: 0.25},
		{name: "example.com/devsy/pkg/e", seconds: 3},
	}, w.times)
}

func (s *timingSuite) TestSummaryListsSlowestFirstWithRelativeNames() {
	w := &timingWriter{times: []packageTime{
		{name: "example.com/devsy/pkg/a", seconds: 1},
		{name: "example.com/devsy/pkg/b", seconds: 9.25},
		{name: "example.com/devsy/pkg/c", seconds: 4},
	}}

	got := w.summary(shardPlan{index: 2, count: 2, module: shardModule})

	s.Equal("### Unit test package times (shard 2/2)\n\n"+
		"3 packages, 14 s of test time in total. Slowest:\n\n"+
		"| Package | Seconds |\n| --- | ---: |\n"+
		"| pkg/b | 9.2 |\n| pkg/c | 4.0 |\n| pkg/a | 1.0 |\n\n", got)
}

func (s *timingSuite) TestSummaryListsStepsInRunOrder() {
	w := &timingWriter{}
	w.addStep("packages", 125*time.Second)
	w.addStep("agent-bootstrap-busybox", 8*time.Second+500*time.Millisecond)

	got := w.summary(shardPlan{index: 1, count: 2, module: shardModule})

	s.Equal("### Unit test step times (shard 1/2)\n\n"+
		"| Step | Seconds |\n| --- | ---: |\n"+
		"| packages | 125.0 |\n| agent-bootstrap-busybox | 8.5 |\n\n", stepSection(got))
}

func stepSection(summary string) string {
	_, section, _ := strings.Cut(summary, "### Unit test step times")
	return "### Unit test step times" + section
}

func (s *timingSuite) TestAddStepOnANilWriterIsIgnored() {
	var w *timingWriter
	s.NotPanics(func() { w.addStep("packages", time.Second) })
}

func (s *timingSuite) TestSummaryShowsOnlyTheSlowestPackages() {
	w := &timingWriter{}
	for i := range slowestPackagesShown + 5 {
		w.times = append(w.times, packageTime{name: "p", seconds: float64(i)})
	}
	s.Equal(slowestPackagesShown, bytes.Count([]byte(w.summary(shardPlan{})), []byte("| p | ")))
}

func (s *timingSuite) TestWriteSummaryAppendsToTheSummaryFile() {
	path := filepath.Join(s.T().TempDir(), "summary.md")
	s.Require().NoError(os.WriteFile(path, []byte("earlier\n"), 0o600))
	w := &timingWriter{times: []packageTime{{name: shardPkgA, seconds: 2}}}
	var stderr bytes.Buffer
	u := unitRunner{
		env:    func(key string) string { return map[string]string{summaryFileEnv: path}[key] },
		stderr: &stderr,
	}

	w.writeSummary(u)

	got, err := os.ReadFile(path)
	s.Require().NoError(err)
	s.Contains(string(got), "earlier\n### Unit test package times\n")
	s.Contains(string(got), "| pkg/a | 2.0 |")
	s.Empty(stderr.String())
}

func (s *timingSuite) TestWriteSummaryWithoutFileOrTimesDoesNothing() {
	var stderr bytes.Buffer
	none := unitRunner{env: func(string) string { return "" }, stderr: &stderr}
	(&timingWriter{times: []packageTime{{name: "a", seconds: 1}}}).writeSummary(none)

	path := filepath.Join(s.T().TempDir(), "summary.md")
	set := unitRunner{env: func(string) string { return path }, stderr: &stderr}
	(&timingWriter{}).writeSummary(set)

	s.NoFileExists(path)
	s.Empty(stderr.String())
}

func (s *timingSuite) TestWriteSummaryReportsAnUnwritablePath() {
	var stderr bytes.Buffer
	path := filepath.Join(s.T().TempDir(), "missing", "summary.md")
	u := unitRunner{env: func(string) string { return path }, stderr: &stderr}

	(&timingWriter{times: []packageTime{{name: "a", seconds: 1}}}).writeSummary(u)

	s.Contains(stderr.String(), "write timing summary")
}
