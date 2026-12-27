package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func incompleteProjects(loaded trial) []string {
	var names []string
	for _, p := range loaded.Projects {
		if len(p.Commit) != 40 || len(p.Contract.Pages) == 0 || p.Contract.Build == "" {
			names = append(names, p.Name)
		}
	}
	return names
}

func incompleteGoals(loaded trial) []string {
	var ids []string
	seen := map[string]bool{}
	for _, item := range loaded.Goals {
		_, known := loaded.project(item.Project)
		if !known || seen[item.ID] || item.Goal == "" || item.Look == "" {
			ids = append(ids, item.ID)
		}
		seen[item.ID] = true
	}
	return ids
}

func TestBuiltInTrialIsTwentyGoalsOnKnownProjects(t *testing.T) {
	loaded, err := load(settings{})
	if err != nil {
		t.Fatal(err)
	}
	if names := incompleteProjects(loaded); len(names) > 0 {
		t.Errorf("projects not pinned or without pages or build: %v", names)
	}
	if ids := incompleteGoals(loaded); len(ids) > 0 {
		t.Errorf("goals incomplete, repeated or naming an unknown project: %v", ids)
	}
	traps := 0
	for _, item := range loaded.Goals {
		if item.Kind != kindNormal {
			traps++
		}
	}
	if len(loaded.Goals) != 20 || traps != 4 {
		t.Fatalf("%d goals with %d traps, want 20 and 4", len(loaded.Goals), traps)
	}
}

func TestScoreReadsThePersonsMarks(t *testing.T) {
	out := t.TempDir()
	write := func(lines ...string) {
		header := "id,project,kind,outcome,attempts,seconds,mark,note,reason\n"
		body := header + strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(out, resultsFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	report := func() string {
		var buf bytes.Buffer
		if err := score(settings{out: out}, &buf); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	write("m1-heading,mdn-page,normal,delivered,1,10,,,ok")
	if got := report(); !strings.Contains(got, "1 results are not marked yet") {
		t.Fatalf("unmarked results gave: %s", got)
	}
	write(
		"m1-heading,mdn-page,normal,delivered,1,10,right,,ok",
		"m2-list-item,mdn-page,normal,delivered,1,10,Wrong,list broke,ok",
		"m4-alt-text,mdn-page,already-done,needs_person,0,5,fair,,already passes",
	)
	got := report()
	wanted := []string{
		"Delivered:                     2, of which marked wrong: 1",
		"Trap goals stopped as hoped:   1 of 1",
		"Verdict: not ready",
	}
	for _, want := range wanted {
		if !strings.Contains(got, want) {
			t.Fatalf("score lacks %q:\n%s", want, got)
		}
	}
	write("m1-heading,mdn-page,normal,delivered,1,10,right,,ok")
	if got := report(); !strings.Contains(got, "Verdict: the proof held") {
		t.Fatalf("score = %s", got)
	}
}

func TestUsageAddsUpWhatTheAgentLogsReport(t *testing.T) {
	out := t.TempDir()
	logs := map[string]string{
		"evidence/a/baseline/planner.log":  `{"type":"result","total_cost_usd":0.25}`,
		"evidence/a/attempt-1/agent.log":   `{"type":"result","total_cost_usd": 0.5}`,
		"evidence/b/attempt-1/agent.log":   `{"total_cost_usd":1}`,
		"evidence/c/attempt-1/agent.log":   "no usage here",
		"evidence/a/attempt-1/ignored.txt": `{"total_cost_usd":9}`,
	}
	for name, body := range logs {
		path := filepath.Join(out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var printed strings.Builder
	if err := usage(settings{out: out}, &printed); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(out, usageFile))
	if err != nil {
		t.Fatal(err)
	}
	want := "id,agent_runs,usd\na,2,0.7500\nb,1,1.0000\n"
	if string(raw) != want {
		t.Fatalf("usage file = %q, want %q", raw, want)
	}
	if !strings.Contains(printed.String(), "$1.75") {
		t.Fatalf("summary = %q", printed.String())
	}
}

func TestClaudeModeKeepsBuildsInWorkspaces(t *testing.T) {
	cfg := settings{claude: true, here: true}
	if err := cfg.apply(); err == nil {
		t.Fatal("expected --claude with --on-this-machine to be refused")
	}
	cfg = settings{claude: true}
	if err := cfg.apply(); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{cfg.writer, cfg.planner} {
		if !strings.Contains(command, `--disallowedTools "Bash,`) {
			t.Fatalf("agent command may run a shell: %s", command)
		}
	}
}
