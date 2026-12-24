package repro

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

type Recipe struct {
	Repository   string            `json:"repository"`
	Ref          string            `json:"ref,omitempty"`
	Issue        string            `json:"issue,omitempty"`
	DevContainer string            `json:"devcontainer,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Steps        []Step            `json:"steps"`
}

type Step struct {
	Name         string `json:"name,omitempty"`
	Run          string `json:"run"`
	ExpectExit   *int   `json:"expectExit,omitempty"`
	ExpectOutput string `json:"expectOutput,omitempty"`
	Timeout      string `json:"timeout,omitempty"`
}

func (s Step) isCheck() bool {
	return s.ExpectExit != nil || s.ExpectOutput != ""
}

func (s Step) timeout(fallback time.Duration) time.Duration {
	if d, err := time.ParseDuration(s.Timeout); err == nil && d > 0 {
		return d
	}
	return fallback
}

const maxRecipeBytes = 1 << 20

func LoadRecipe(path string) (Recipe, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Recipe{}, fmt.Errorf("read recipe: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxRecipeBytes {
		return Recipe{}, fmt.Errorf("recipe %s is not a file of at most 1 MiB", path)
	}
	data, err := os.ReadFile(path) //nolint:gosec // the user names the recipe file
	if err != nil {
		return Recipe{}, fmt.Errorf("read recipe: %w", err)
	}
	var recipe Recipe
	if err := yaml.UnmarshalStrict(data, &recipe); err != nil {
		return Recipe{}, fmt.Errorf("parse recipe %s: %w", path, err)
	}
	return recipe, nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var repositoryPrefixes = []string{"https://", "http://", "ssh://", "git@", "file://"}

func (r Recipe) Validate() error {
	if !slices.ContainsFunc(repositoryPrefixes, func(prefix string) bool {
		return strings.HasPrefix(r.Repository, prefix)
	}) {
		return fmt.Errorf("repository %q must be a git URL starting with %s",
			r.Repository, strings.Join(repositoryPrefixes, ", "))
	}
	if strings.HasPrefix(r.Ref, "-") || strings.ContainsAny(r.Ref, " \t\r\n:") {
		return fmt.Errorf("invalid ref %q", r.Ref)
	}
	for name := range r.Env {
		if !envName.MatchString(name) {
			return fmt.Errorf("invalid env name %q", name)
		}
	}
	return validateSteps(r.Steps)
}

func validateSteps(steps []Step) error {
	if len(steps) == 0 {
		return errors.New("at least one step is required")
	}
	for i, step := range steps {
		if err := step.validate(); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

func (s Step) validate() error {
	if strings.TrimSpace(s.Run) == "" {
		return errors.New("no command")
	}
	if s.Timeout == "" {
		return nil
	}
	if d, err := time.ParseDuration(s.Timeout); err != nil || d <= 0 {
		return fmt.Errorf("invalid timeout %q", s.Timeout)
	}
	return nil
}
