package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
)

const gitCommand = "git"

type decision struct {
	name     string
	selected bool
	reason   string
}

type changeSet struct {
	event string
	light bool
	files []string
}

type changeDetector struct {
	components *Components
	graphs     graphLoader
}

type changesFlags struct {
	event        string
	base         string
	changedFiles string
	light        bool
}

func changesCLI(args []string, stdout, stderr io.Writer) int {
	set, detector, code := prepareChanges("changes", args, stderr)
	if code >= 0 {
		return code
	}
	decisions := detector.decide(context.Background(), set)
	for _, d := range decisions {
		_, _ = fmt.Fprintf(stdout, "%s=%s\n", d.name, strconv.FormatBool(d.selected))
		printDecision(stderr, d)
	}
	return 0
}

func explainCLI(args []string, stdout, stderr io.Writer) int {
	set, detector, code := prepareChanges("explain", args, stderr)
	if code >= 0 {
		return code
	}
	m, err := LoadManifest()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci explain: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "%d changed files\n\ncomponents:\n", len(set.files))
	for _, d := range detector.decide(context.Background(), set) {
		printDecision(stdout, d)
	}
	_, _ = fmt.Fprintln(stdout, "\ne2e suites on a pull request:")
	for _, d := range suiteDecisions(m, set.files) {
		printDecision(stdout, d)
	}
	return 0
}

func printDecision(w io.Writer, d decision) {
	verb := "skip"
	if d.selected {
		verb = "run "
	}
	_, _ = fmt.Fprintf(w, "  %s %s: %s\n", verb, d.name, d.reason)
}

func prepareChanges(
	name string,
	args []string,
	stderr io.Writer,
) (changeSet, changeDetector, int) {
	var f changesFlags
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.event, "event", pullRequestEvent, "GitHub event that started the run")
	fs.StringVar(&f.base, "base", "origin/main", "commit to compare HEAD with")
	fs.StringVar(&f.changedFiles, "changed-files", "", "file listing changed paths")
	fs.BoolVar(&f.light, "light", false, "the push changes only files no Go job reads")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return changeSet{}, changeDetector{}, 2
	}
	components, err := LoadComponents()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci %s: %v\n", name, err)
		return changeSet{}, changeDetector{}, 1
	}
	set := changeSet{event: f.event, light: f.light}
	if f.event == pullRequestEvent {
		set.files, err = changedPaths(context.Background(), execRunner{}, f)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "ci %s: %v\n", name, err)
			return changeSet{}, changeDetector{}, 1
		}
	}
	graphs := graphLoader{runner: execRunner{}}
	graphs.root, err = repoRoot(context.Background(), graphs.runner)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci %s: %v\n", name, err)
		return changeSet{}, changeDetector{}, 1
	}
	return set, changeDetector{components: components, graphs: graphs}, -1
}

func gitOutput(ctx context.Context, runner commandRunner, args ...string) (string, error) {
	var out, stderr bytes.Buffer
	err := runner.Run(ctx, commandSpec{Name: gitCommand, Args: args, Stdout: &out, Stderr: &stderr})
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, stderr.String())
	}
	return out.String(), nil
}

func repoRoot(ctx context.Context, runner commandRunner) (string, error) {
	out, err := gitOutput(ctx, runner, "rev-parse", "--show-toplevel")
	return string(bytes.TrimSpace([]byte(out))), err
}

func changedPaths(ctx context.Context, runner commandRunner, f changesFlags) ([]string, error) {
	if f.changedFiles != "" {
		return readMatrixChangedFiles(f.changedFiles)
	}
	out, err := gitOutput(ctx, runner,
		"diff", "--name-only", "-z", "--no-renames", "--merge-base", f.base, "HEAD")
	if err != nil {
		return nil, err
	}
	return splitChangedFiles(out, "\x00", false), nil
}

func (d changeDetector) decide(ctx context.Context, set changeSet) []decision {
	names := d.components.names()
	decisions := make([]decision, 0, len(names))
	for _, name := range names {
		selected, reason := d.component(ctx, d.components.Components[name], set)
		decisions = append(decisions, decision{name: name, selected: selected, reason: reason})
	}
	return decisions
}

func (d changeDetector) component(
	ctx context.Context,
	c Component,
	set changeSet,
) (selected bool, reason string) {
	switch {
	case set.event != pullRequestEvent && set.light:
		return false, "the push changes only documentation or site files"
	case set.event != pullRequestEvent:
		return true, "everything runs outside pull requests"
	case len(set.files) == 0:
		return true, "the changed files are unknown"
	}
	if file, pattern, ok := firstMatch(set.files, d.components.FullRun); ok {
		return true, file + " matches full_run " + pattern
	}
	if file, pattern, ok := firstMatch(set.files, c.Paths); ok {
		return true, file + " matches " + pattern
	}
	return d.imports(ctx, c, set.files)
}

func (d changeDetector) imports(
	ctx context.Context,
	c Component,
	files []string,
) (selected bool, reason string) {
	if len(c.Packages) == 0 {
		return false, "no changed file matches its paths"
	}
	graph, err := d.graphs.load(ctx, c.Packages)
	if err != nil {
		return true, "cannot read the import graph: " + err.Error()
	}
	if i := slices.IndexFunc(files, graph.uses); i >= 0 {
		return true, files[i] + " is part of a package it imports"
	}
	if i := slices.IndexFunc(files, func(file string) bool {
		return removedPackage(d.graphs.root, file)
	}); i >= 0 {
		return true, files[i] + " belonged to a removed package"
	}
	return false, "no changed file matches its paths or imports"
}

func firstMatch(files, patterns []string) (file, pattern string, ok bool) {
	for _, candidate := range files {
		for _, glob := range patterns {
			if matchGlob(glob, candidate) {
				return candidate, glob, true
			}
		}
	}
	return "", "", false
}

func suiteDecisions(m *Manifest, files []string) []decision {
	opts := selectionOptions{mode: selectionModePR, changedFiles: files, secretAvailable: true}
	full, core := opts.scope(m)
	decisions := []decision{}
	for _, group := range []string{groupUnprivileged, groupIntegration, groupMicrosandbox} {
		for _, s := range m.SuitesIn(group) {
			d := decision{name: s.Title(), selected: opts.includes(s, full, core)}
			switch {
			case full:
				d.reason = "a changed file matches selection.full_run_paths"
			case core && s.PRSmoke:
				d.reason = "smoke suite, and a core, CI or unclaimed Go path changed"
			case d.selected:
				file, pattern, _ := firstMatch(files, s.Paths)
				d.reason = file + " matches " + pattern
			default:
				d.reason = "no changed file matches its paths"
			}
			decisions = append(decisions, d)
		}
	}
	return decisions
}
