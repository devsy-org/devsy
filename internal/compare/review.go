package compare

import (
	"context"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type FileChange struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary,omitempty"`
	Only    bool   `json:"only,omitempty"`
}

type Review struct {
	ID    string       `json:"id"`
	Files []FileChange `json:"files"`
	Watch []string     `json:"watch,omitempty"`
}

var dependencyFiles = []string{
	"go.mod", "go.sum", "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
	"requirements.txt", "pyproject.toml", "Cargo.toml", "Cargo.lock", "Gemfile", "Gemfile.lock",
}

var buildFiles = []string{"Dockerfile", "Makefile", "devcontainer.json"}

func (s Store) Review(ctx context.Context, c *Comparison) ([]Review, error) {
	reviews := make([]Review, 0, len(c.Candidates))
	touched := map[string]int{}
	for _, cand := range c.Candidates {
		files, err := s.files(ctx, c, cand)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			touched[file.Path]++
		}
		reviews = append(reviews, Review{ID: cand.ID, Files: files})
	}
	smallest := smallestChange(c)
	for i, cand := range c.Candidates {
		for j := range reviews[i].Files {
			reviews[i].Files[j].Only = touched[reviews[i].Files[j].Path] == 1 && len(touched) > 1
		}
		reviews[i].Watch = watch(cand, reviews[i].Files, smallest)
	}
	return reviews, nil
}

func (s Store) files(ctx context.Context, c *Comparison, cand *Candidate) ([]FileChange, error) {
	if cand.Tree == "" || cand.Files == 0 {
		return []FileChange{}, nil
	}
	bare := s.source(c.Name)
	status, err := gitOutput(ctx, bare,
		"diff", "--name-status", "--no-renames", "-z", c.Base, cand.Tree)
	if err != nil {
		return nil, err
	}
	states := map[string]string{}
	fields := strings.Split(strings.TrimRight(status, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		states[fields[i+1]] = fields[i]
	}
	stat, err := gitOutput(ctx, bare, "diff", "--numstat", "--no-renames", "-z", c.Base, cand.Tree)
	if err != nil {
		return nil, err
	}
	files := []FileChange{}
	for record := range strings.SplitSeq(strings.TrimRight(stat, "\x00"), "\x00") {
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		added, addErr := strconv.Atoi(parts[0])
		removed, _ := strconv.Atoi(parts[1])
		files = append(files, FileChange{
			Path: parts[2], Status: states[parts[2]],
			Added: added, Removed: removed, Binary: addErr != nil,
		})
	}
	sort.SliceStable(files, func(i, j int) bool {
		return files[i].Added+files[i].Removed > files[j].Added+files[j].Removed
	})
	return files, nil
}

func smallestChange(c *Comparison) int {
	smallest := 0
	for _, cand := range c.Candidates {
		lines := cand.Insertions + cand.Deletions
		if cand.Files > 0 && (smallest == 0 || lines < smallest) {
			smallest = lines
		}
	}
	return smallest
}

func watch(cand *Candidate, files []FileChange, smallest int) []string {
	lines := cand.Insertions + cand.Deletions
	checks := []struct {
		hit  bool
		text string
	}{
		{cand.Tests == TestsFailed, "tests failed"},
		{cand.Files > 0 && cand.Tests == "", "not tested"},
		{
			cand.State != StateChanged && cand.Files > 0,
			"the agent did not finish (" + string(cand.State) + ")",
		},
		{count(files, removesTests) > 0, "removes or rewrites lines in test files"},
		{count(files, isDeleted) > 0, "deletes files"},
		{count(files, isBinary) > 0, "changes binary files"},
		{count(files, touchesDependencies) > 0, "changes dependencies"},
		{count(files, touchesBuild) > 0, "changes the build or CI"},
		{
			smallest > 0 && lines > 3*smallest && lines > 50,
			"much larger than the other changes",
		},
	}
	var notes []string
	for _, check := range checks {
		if check.hit {
			notes = append(notes, check.text)
		}
	}
	return notes
}

func count(files []FileChange, match func(FileChange) bool) int {
	total := 0
	for _, file := range files {
		if match(file) {
			total++
		}
	}
	return total
}

func isDeleted(file FileChange) bool { return file.Status == "D" }

func isBinary(file FileChange) bool { return file.Binary }

func removesTests(file FileChange) bool {
	return isTest(file.Path) && (file.Status == "D" || file.Removed > 0)
}

func touchesDependencies(file FileChange) bool {
	return slices.Contains(dependencyFiles, path.Base(file.Path))
}

func touchesBuild(file FileChange) bool {
	return strings.HasPrefix(file.Path, ".github/") || strings.HasPrefix(file.Path, ".gitlab-ci") ||
		slices.Contains(buildFiles, path.Base(file.Path))
}

func isTest(file string) bool {
	base := path.Base(file)
	return strings.Contains(base, "_test.") || strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") || strings.HasPrefix(base, "test_") ||
		strings.Contains("/"+file, "/tests/") || strings.Contains("/"+file, "/__tests__/")
}
