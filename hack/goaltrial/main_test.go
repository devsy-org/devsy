package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltInTrialIsTwentyGoalsOnKnownProjects(t *testing.T) {
	loaded, err := load(settings{})
	if err != nil {
		t.Fatal(err)
	}
	projects := map[string]bool{}
	for _, p := range loaded.Projects {
		if len(p.Commit) != 40 || len(p.Contract.Pages) == 0 || p.Contract.Build == "" {
			t.Errorf("project %s is not pinned or has no pages or build", p.Name)
		}
		projects[p.Name] = true
	}
	seen := map[string]bool{}
	traps := 0
	for _, item := range loaded.Goals {
		if !projects[item.Project] || seen[item.ID] || item.Goal == "" || item.Look == "" {
			t.Errorf("goal %s is incomplete, repeated or names an unknown project", item.ID)
		}
		seen[item.ID] = true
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
	for _, want := range []string{"Delivered:                     2, of which marked wrong: 1", "Trap goals stopped as hoped:   1 of 1", "Verdict: not ready"} {
		if !strings.Contains(got, want) {
			t.Fatalf("score lacks %q:\n%s", want, got)
		}
	}
	write("m1-heading,mdn-page,normal,delivered,1,10,right,,ok")
	if got := report(); !strings.Contains(got, "Verdict: the proof held") {
		t.Fatalf("score = %s", got)
	}
}
