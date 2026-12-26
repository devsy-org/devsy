package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/goal"
)

const contractPath = ".devsy/delivery.json"

func git(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf(
			"git %s: %w: %s",
			strings.Join(args, " "),
			err,
			strings.TrimSpace(string(out)),
		)
	}
	return nil
}

func writeContract(dir string, p project) error {
	raw, err := json.MarshalIndent(p.Contract, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, filepath.FromSlash(contractPath))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o600)
}

func (p project) key() string {
	contract, _ := json.Marshal(p.Contract)
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s", p.Repository, p.Commit, contract))
	return hex.EncodeToString(sum[:])
}

func prepare(ctx context.Context, out string, p project) (string, error) {
	dir := filepath.Join(out, "projects", p.Name)
	keyPath := filepath.Join(dir, ".git", "goaltrial-key")
	if key, err := os.ReadFile(keyPath); err == nil && string(key) == p.key() {
		return dir, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	fetch := [][]string{
		{"init", "-q", "-b", baseBranch},
		{"fetch", "-q", "--depth", "1", p.Repository, p.Commit},
		{"reset", "-q", "--hard", "FETCH_HEAD"},
	}
	commit := [][]string{
		{"add", "-f", contractPath},
		{
			"-c", "user.name=Goal trial", "-c", "user.email=trial@devsy.invalid",
			"commit", "-q", "-m", "add the delivery contract for the trial",
		},
	}
	if err := gitSteps(ctx, dir, fetch); err != nil {
		return "", err
	}
	if err := writeContract(dir, p); err != nil {
		return "", err
	}
	if err := gitSteps(ctx, dir, commit); err != nil {
		return "", err
	}
	return dir, os.WriteFile(keyPath, []byte(p.key()), 0o600)
}

func gitSteps(ctx context.Context, dir string, steps [][]string) error {
	for _, step := range steps {
		if err := git(ctx, dir, step...); err != nil {
			return err
		}
	}
	return nil
}

func splitAgent(value string) (name, command string) {
	name, command, found := strings.Cut(value, "=")
	if !found || strings.ContainsAny(name, " \t/") {
		return value, ""
	}
	return name, command
}

func (cfg *settings) workspace(p project, agentsHere bool) *goal.WorkspaceSpec {
	if cfg.here {
		return nil
	}
	return &goal.WorkspaceSpec{Devsy: cfg.devsy, FallbackImage: p.Image, AgentsOnHost: agentsHere}
}

func checkProject(ctx context.Context, cfg settings, p project) (*goal.Record, error) {
	dir, err := prepare(ctx, cfg.out, p)
	if err != nil {
		return nil, err
	}
	task := goal.Task{
		ID:     "check-" + p.Name,
		Goal:   "Check that the trial's contract works on the untouched project",
		Source: dir, Base: baseBranch, Agent: "true", AgentName: "nobody",
		MaxAttempts: 1, Pages: p.Contract.Pages[:1], Workspace: cfg.workspace(p, true),
	}
	return goal.Run(ctx, task, goal.Options{StateDir: filepath.Join(cfg.out, "check"), Fresh: true})
}

func check(ctx context.Context, cfg settings, stdout io.Writer) error {
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	failed := 0
	for _, p := range loaded.Projects {
		record, err := checkProject(ctx, cfg, p)
		if err != nil {
			return err
		}
		if record.Outcome == goal.OutcomeRejected && record.Attempts == 1 {
			say(stdout, "ok    %s: builds, deploys, guards hold, pages are steady\n", p.Name)
			continue
		}
		failed++
		say(stdout, "FAIL  %s: %s\n", p.Name, record.Reason)
	}
	if failed > 0 {
		return fmt.Errorf("%d project contracts need fixing before the trial", failed)
	}
	return nil
}
