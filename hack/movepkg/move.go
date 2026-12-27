package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var reference = regexp.MustCompile(`(devsy/|\*\*/|(?:\.\.?/)+|^|[^\w./-])pkg(/[\w./*-]*[\w*])`)

var untouched = []string{"go.mod", "go.sum", "package-lock.json", "THIRD_PARTY_LICENSES.md"}

type move struct {
	packages map[string]bool
}

func newMove(tracked, args []string) (move, error) {
	moved := move{packages: map[string]bool{}}
	for _, name := range tracked {
		if path.Ext(name) == ".go" && strings.HasPrefix(name, "pkg/") {
			moved.packages[path.Dir(name)] = false
		}
	}
	for _, arg := range args {
		name := path.Clean(arg)
		if _, ok := moved.packages[name]; !ok {
			return move{}, fmt.Errorf("%s is not a package under pkg/", arg)
		}
		moved.packages[name] = true
	}
	return moved, nil
}

func (m move) includes(name string) bool {
	for dir := name; dir != "." && dir != "pkg"; dir = path.Dir(dir) {
		if selected, ok := m.packages[dir]; ok {
			return selected
		}
		if dir == name && m.includesAllUnder(dir) {
			return true
		}
	}
	return false
}

func (m move) includesAllUnder(dir string) bool {
	found := false
	for name, selected := range m.packages {
		if !strings.HasPrefix(name, dir+"/") {
			continue
		}
		if !selected {
			return false
		}
		found = true
	}
	return found
}

func destination(name string) string {
	return "internal/" + strings.TrimPrefix(name, "pkg/")
}

func (m move) files(ctx context.Context, tracked []string) error {
	for _, name := range tracked {
		if !strings.HasPrefix(name, "pkg/") || !m.includes(path.Dir(name)) {
			continue
		}
		if err := moveFile(ctx, name, destination(name)); err != nil {
			return fmt.Errorf("move %s: %w", name, err)
		}
	}
	return nil
}

func (m move) rewrite(content string) string {
	return reference.ReplaceAllStringFunc(content, func(match string) string {
		parts := reference.FindStringSubmatch(match)
		name := strings.TrimRight("pkg"+parts[2], "/*")
		if !m.includes(name) && !m.includes(strings.TrimSuffix(name, path.Ext(name))) {
			return match
		}
		return parts[1] + destination("pkg"+parts[2])
	})
}

func (m move) references(ctx context.Context) ([]string, error) {
	tracked, err := trackedFiles(ctx)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, name := range tracked {
		if skipped(name) {
			continue
		}
		updated, err := m.rewriteFile(name)
		if err != nil {
			return nil, fmt.Errorf("rewrite %s: %w", name, err)
		}
		if updated {
			changed = append(changed, name)
		}
	}
	return changed, nil
}

func skipped(name string) bool {
	return name == pendingFile || strings.HasPrefix(name, toolDir) ||
		slices.Contains(untouched, path.Base(name))
}

func (m move) rewriteFile(name string) (bool, error) {
	content, ok, err := readText(name)
	if err != nil || !ok {
		return false, err
	}
	updated := m.rewrite(content)
	if updated == content {
		return false, nil
	}
	return true, os.WriteFile(filepath.Clean(name), []byte(updated), 0o600)
}

func (m move) pending() error {
	content, err := os.ReadFile(pendingFile)
	if err != nil {
		return err
	}
	remaining := slices.DeleteFunc(strings.Fields(string(content)), m.includes)
	updated := strings.Join(remaining, "\n") + "\n"
	return os.WriteFile(pendingFile, []byte(updated), 0o600)
}
