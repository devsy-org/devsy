package batch

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/devsy-org/devsy/internal/git"
)

type RepoSpec struct {
	URL         string
	Ref         string
	TestCommand string
}

var unsafeSlug = regexp.MustCompile(`[^a-z0-9]+`)

func ParseRepo(value string) (RepoSpec, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "-") {
		return RepoSpec{}, fmt.Errorf("invalid repository %q", value)
	}
	if info, err := os.Stat(value); err == nil && info.IsDir() {
		return localRepo(value)
	}
	info := git.NormalizeRepository(value)
	if info.PR != "" || info.Commit != "" || info.SubPath != "" {
		return RepoSpec{}, fmt.Errorf(
			"invalid repository %q: only a URL or path with an optional @branch is supported",
			value,
		)
	}
	return RepoSpec{URL: info.Repository, Ref: info.Branch}, nil
}

func localRepo(dir string) (RepoSpec, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return RepoSpec{}, fmt.Errorf("resolve repository %q: %w", dir, err)
	}
	return RepoSpec{URL: abs}, nil
}

func ParseReposFile(r io.Reader) ([]RepoSpec, error) {
	var specs []RepoSpec
	scanner := bufio.NewScanner(r)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		repo, test, _ := strings.Cut(text, " -- ")
		spec, err := ParseRepo(repo)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		spec.TestCommand = strings.TrimSpace(test)
		specs = append(specs, spec)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read repository list: %w", err)
	}
	return specs, nil
}

func newRepos(name string, specs []RepoSpec) ([]*Repo, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("no repositories given")
	}
	if len(specs) > maxRepos {
		return nil, fmt.Errorf("a batch holds at most %d repositories", maxRepos)
	}
	seen := map[string]bool{}
	repos := make([]*Repo, 0, len(specs))
	for _, spec := range specs {
		slug := slugFor(spec)
		if seen[slug] {
			return nil, fmt.Errorf("repository %q is listed twice", spec.URL)
		}
		seen[slug] = true
		repos = append(repos, &Repo{
			URL:         spec.URL,
			Ref:         spec.Ref,
			TestCommand: spec.TestCommand,
			Slug:        slug,
			Workspace:   workspaceID(name, slug),
			Status:      StatusPending,
		})
	}
	return repos, nil
}

func slugFor(spec RepoSpec) string {
	base := strings.TrimSuffix(path.Base(filepath.ToSlash(spec.URL)), ".git")
	base = strings.Trim(unsafeSlug.ReplaceAllString(strings.ToLower(base), "-"), "-")
	return clip(base, 20) + "-" + shortHash(spec.URL+"@"+spec.Ref)
}

func workspaceID(name, slug string) string {
	return "batch-" + clip(name, 14) + "-" + clip(slug, 18) + "-" + shortHash(name+"/"+slug)
}

func clip(value string, length int) string {
	if len(value) > length {
		value = value[:length]
	}
	return strings.Trim(value, "-")
}

func shortHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:6]
}
