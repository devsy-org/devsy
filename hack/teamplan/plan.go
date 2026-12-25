package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

type Check struct {
	Name  string `json:"name"`
	Run   string `json:"run"`
	Stage string `json:"stage,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

type TaskSpec struct {
	ID     string   `json:"id"`
	Goal   string   `json:"goal"`
	Needs  []string `json:"needs,omitempty"`
	Paths  []string `json:"paths,omitempty"`
	Pages  []string `json:"pages,omitempty"`
	Checks []Check  `json:"checks,omitempty"`
	Agents []string `json:"agents,omitempty"`
}

type Plan struct {
	Name        string            `json:"name"`
	Goal        string            `json:"goal"`
	Source      string            `json:"source"`
	Base        string            `json:"base,omitempty"`
	Parallel    int               `json:"parallel,omitempty"`
	Batch       int               `json:"batch,omitempty"`
	MaxAttempts int               `json:"maxAttempts,omitempty"`
	Timeout     string            `json:"timeout,omitempty"`
	Checks      []Check           `json:"checks"`
	Agents      map[string]string `json:"agents"`
	Tasks       []TaskSpec        `json:"tasks"`
}

func LoadPlan(file string) (*Plan, string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, "", err
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, "", fmt.Errorf("read plan: %w", err)
	}
	if p.Base == "" {
		p.Base = "HEAD"
	}
	if p.Parallel <= 0 {
		p.Parallel = 1
	}
	if p.Batch <= 0 {
		p.Batch = 1
	}
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = 3
	}
	if p.Timeout == "" {
		p.Timeout = "10m"
	}
	if err := p.Validate(); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	return &p, hex.EncodeToString(sum[:]), nil
}

func (p *Plan) TaskTimeout() time.Duration {
	d, err := time.ParseDuration(p.Timeout)
	if err != nil {
		return 10 * time.Minute
	}
	return d
}

func (p *Plan) Task(id string) *TaskSpec {
	for i := range p.Tasks {
		if p.Tasks[i].ID == id {
			return &p.Tasks[i]
		}
	}
	return nil
}

func (p *Plan) Validate() error {
	if p.Name == "" || strings.ContainsAny(p.Name, "/ \t") {
		return errors.New("plan needs a name without spaces or slashes")
	}
	if len(p.Tasks) == 0 {
		return errors.New("plan has no tasks")
	}
	if len(p.Checks) == 0 {
		return errors.New("plan needs at least one whole-project check")
	}
	if _, err := time.ParseDuration(p.Timeout); err != nil {
		return fmt.Errorf("timeout: %w", err)
	}
	seen := map[string]bool{}
	for _, t := range p.Tasks {
		if t.ID == "" || strings.ContainsAny(t.ID, "/ \t") {
			return fmt.Errorf("task id %q is empty or has spaces or slashes", t.ID)
		}
		if seen[t.ID] {
			return fmt.Errorf("task %s is listed twice", t.ID)
		}
		seen[t.ID] = true
		if len(p.agentsFor(&t)) == 0 {
			return fmt.Errorf("task %s has no agent", t.ID)
		}
		for _, a := range t.Agents {
			if _, ok := p.Agents[a]; !ok {
				return fmt.Errorf("task %s names unknown agent %s", t.ID, a)
			}
		}
	}
	for _, t := range p.Tasks {
		for _, n := range t.Needs {
			if !seen[n] {
				return fmt.Errorf("task %s needs unknown task %s", t.ID, n)
			}
		}
	}
	return p.checkCycles()
}

func (p *Plan) checkCycles() error {
	const (
		visiting = 1
		finished = 2
	)
	mark := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch mark[id] {
		case visiting:
			return fmt.Errorf("task %s depends on itself through other tasks", id)
		case finished:
			return nil
		}
		mark[id] = visiting
		for _, n := range p.Task(id).Needs {
			if err := visit(n); err != nil {
				return err
			}
		}
		mark[id] = finished
		return nil
	}
	for _, t := range p.Tasks {
		if err := visit(t.ID); err != nil {
			return err
		}
	}
	return nil
}

func (p *Plan) agentsFor(t *TaskSpec) []string {
	if len(t.Agents) > 0 {
		return t.Agents
	}
	names := make([]string, 0, len(p.Agents))
	for name := range p.Agents {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (t *TaskSpec) Hash() string {
	raw, _ := json.Marshal(t)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func pathAllowed(patterns []string, file string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pattern := range patterns {
		if matchPath(pattern, file) {
			return true
		}
	}
	return false
}

func matchPath(pattern, file string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "/**"); ok {
		return file == prefix || strings.HasPrefix(file, prefix+"/")
	}
	ok, err := path.Match(pattern, file)
	return err == nil && ok
}

func scopesOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for _, x := range a {
		for _, y := range b {
			if patternsOverlap(x, y) {
				return true
			}
		}
	}
	return false
}

func patternsOverlap(x, y string) bool {
	px, dirX := strings.CutSuffix(x, "/**")
	py, dirY := strings.CutSuffix(y, "/**")
	switch {
	case dirX && dirY:
		return px == py || strings.HasPrefix(px, py+"/") || strings.HasPrefix(py, px+"/")
	case dirX:
		return matchPath(x, y) || strings.HasPrefix(y, px+"/")
	case dirY:
		return matchPath(y, x) || strings.HasPrefix(x, py+"/")
	}
	return x == y || matchPath(x, y) || matchPath(y, x)
}
