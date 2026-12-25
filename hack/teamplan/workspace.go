package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type devsyWorkspace struct {
	binary string
	home   string
	id     string
	dir    string
	log    string
	extra  string
}

func shQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func (w *devsyWorkspace) env() []string {
	return []string{"DEVSY_HOME=" + w.home}
}

func (w *devsyWorkspace) up(ctx context.Context) error {
	command := fmt.Sprintf("%s workspace up %s --id %s --ide none --ssh-configure=false --result-format plain --log-format plain%s",
		shQuote(w.binary), shQuote(w.dir), shQuote(w.id), w.extra)
	out, code, err := runShell(ctx, w.dir, command, w.env(), w.log)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("workspace %s did not start: %s", w.id, tail(out, 6))
	}
	return nil
}

func (w *devsyWorkspace) run(ctx context.Context, command string, env []string, logFile string) (string, int, error) {
	var script strings.Builder
	for _, pair := range env {
		name, value, _ := strings.Cut(pair, "=")
		fmt.Fprintf(&script, "export %s=%s\n", name, shQuote(value))
	}
	script.WriteString(command)
	wrapped := fmt.Sprintf("%s workspace exec %s --log-level error --no-status -- sh -c %s",
		shQuote(w.binary), shQuote(w.id), shQuote(script.String()))
	out, code, err := runShell(ctx, w.dir, wrapped, w.env(), logFile)
	lines := strings.Split(out, "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool { return strings.HasPrefix(line, `{"kind":`) })
	return strings.Join(lines, "\n"), code, err
}

func (w *devsyWorkspace) remove() {
	command := fmt.Sprintf("%s workspace delete %s --force --ignore-not-found", shQuote(w.binary), shQuote(w.id))
	_, _, _ = runShell(context.Background(), filepath.Dir(w.dir), command, w.env(), w.log)
}

func carryTools(work, planDir string) ([]string, error) {
	tools := filepath.Join(work, ".teamplan")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		return nil, err
	}
	self := os.Getenv("TEAMPLAN")
	raw, err := os.ReadFile(self)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tools, "teamplan"), raw, 0o755); err != nil {
		return nil, err
	}
	agents := filepath.Join(planDir, "agents")
	if _, err := os.Stat(agents); err == nil {
		if err := os.CopyFS(filepath.Join(tools, "agents"), os.DirFS(agents)); err != nil {
			return nil, err
		}
	}
	exclude := filepath.Join(work, ".git", "info", "exclude")
	if err := os.WriteFile(exclude, []byte(".teamplan/\n"), 0o644); err != nil {
		return nil, err
	}
	return []string{"TEAMPLAN=$PWD/.teamplan/teamplan", "TEAMPLAN_PLAN_DIR=$PWD/.teamplan"}, nil
}
