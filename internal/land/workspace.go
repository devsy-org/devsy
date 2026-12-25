package land

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
)

const (
	defaultCheckLimit = 10 * time.Minute
	markerFile        = ".devsy-land"
	staleExit         = 97
)

func (l *lander) workspaceID() string {
	sum := sha256.Sum256([]byte(l.dir))
	return "land-" + hex.EncodeToString(sum[:5])
}

func (l *lander) removeWorkspace(ctx context.Context) {
	l.ready = false
	if l.req.Workspaces == nil {
		return
	}
	log, closeLog := l.openLog("workspace.log")
	defer closeLog()
	_ = l.req.Workspaces.Delete(ctx, l.workspaceID(), log)
}

func (l *lander) openLog(name string) (log *os.File, closeLog func()) {
	path := filepath.Join(l.dir, "logs", name)
	//nolint:gosec // a file in the state folder
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, func() {}
	}
	return file, func() { _ = file.Close() }
}

func (l *lander) setup() string {
	tree, _ := git(l.scratch, "rev-parse", "-q", "--verify", "HEAD:.devcontainer")
	file, _ := git(l.scratch, "rev-parse", "-q", "--verify", "HEAD:.devcontainer.json")
	return fmt.Sprintf("%s %s trusted=%t", tree, file, l.req.Trust)
}

func (l *lander) workspace(ctx context.Context) error {
	if l.ready {
		return nil
	}
	if l.req.Workspaces == nil {
		return errors.New("no way to start a workspace for the checks")
	}
	setup := l.setup()
	if !l.req.Fresh && l.log.Setup == setup && l.exec(ctx, "true", nil) == nil {
		l.ready = true
		return nil
	}
	return l.rebuild(ctx, setup)
}

func (l *lander) rebuild(ctx context.Context, setup string) error {
	l.removeWorkspace(ctx)
	log, closeLog := l.openLog("workspace.log")
	defer closeLog()
	err := l.req.Workspaces.Up(ctx, batch.UpRequest{
		ID: l.workspaceID(), Dir: l.copy, Options: batch.Options{Trusted: l.req.Trust}, Log: log,
	})
	if err != nil {
		l.log.Setup = ""
		_ = l.saveLog()
		return fmt.Errorf(
			"start the workspace for the checks (see %s): %w",
			filepath.Join(l.dir, "logs", "workspace.log"),
			err,
		)
	}
	l.log.Setup = setup
	l.ready = true
	return l.saveLog()
}

func (l *lander) exec(ctx context.Context, script string, out *bytes.Buffer) error {
	streams := batch.Streams{Script: script + "\n"}
	if out != nil {
		streams.Stdout, streams.Stderr = out, out
	}
	return l.req.Workspaces.Exec(ctx, l.workspaceID(), streams)
}

func (l *lander) guarded(command string) string {
	return fmt.Sprintf(
		"test \"$(cat %s 2>/dev/null)\" = %s || exit %d\n%s",
		markerFile,
		l.exported,
		staleExit,
		command,
	)
}

func (l *lander) run(
	ctx context.Context,
	command, logFile string,
) (out string, code int, err error) {
	out, code, err = l.runOnce(ctx, command, logFile)
	if err == nil && code == staleExit {
		if err := l.rebuild(ctx, l.setup()); err != nil {
			l.broken = err
			return err.Error(), -1, err
		}
		out, code, err = l.runOnce(ctx, command, logFile)
		if err == nil && code == staleExit {
			err = errors.New("the workspace does not show the files that are being checked")
			l.broken = err
			return err.Error(), -1, err
		}
	}
	return out, code, err
}

func (l *lander) runOnce(
	ctx context.Context,
	command, logFile string,
) (text string, code int, err error) {
	limit := l.req.Timeout
	if limit <= 0 {
		limit = defaultCheckLimit
	}
	if err := l.workspace(ctx); err != nil {
		l.broken = err
		return err.Error(), -1, err
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var out bytes.Buffer
	err = l.exec(limited, l.guarded(command), &out)
	_ = os.WriteFile(logFile, []byte("$ "+command+"\n"+out.String()), 0o600)
	if err == nil {
		return out.String(), 0, nil
	}
	if ctx.Err() != nil {
		return out.String(), -1, ctx.Err()
	}
	if limited.Err() != nil {
		l.removeWorkspace(context.WithoutCancel(ctx))
		l.log.Setup = ""
		_ = l.saveLog()
		return out.String() + "\nstopped: the check ran longer than " + limit.String(), -1, nil
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return out.String(), exit.ExitCode(), nil
	}
	return out.String(), 1, nil
}

func (l *lander) emptyCopy() error {
	if err := os.MkdirAll(l.copy, 0o750); err != nil {
		return err
	}
	entries, err := os.ReadDir(l.copy)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(l.copy, entry.Name())); err != nil {
			return fmt.Errorf("empty the folder the checks run in: %w", err)
		}
	}
	return nil
}

func (l *lander) export(commit string) error {
	sha, err := git(l.scratch, "rev-parse", "--verify", commit+"^{commit}")
	if err != nil {
		return err
	}
	if err := l.emptyCopy(); err != nil {
		return err
	}
	//nolint:gosec // sha comes from git rev-parse
	archive := exec.CommandContext(context.Background(), "git", "archive", "--format=tar", sha)
	archive.Dir = l.scratch
	//nolint:gosec // the folder is in the state folder
	unpack := exec.CommandContext(context.Background(), "tar", "-x", "-C", l.copy)
	pipe, err := archive.StdoutPipe()
	if err != nil {
		return err
	}
	unpack.Stdin = pipe
	if err := unpack.Start(); err != nil {
		return err
	}
	if err := errors.Join(archive.Run(), unpack.Wait()); err != nil {
		return fmt.Errorf("copy the files for the checks: %w", err)
	}
	l.exported = sha
	//nolint:gosec // the workspace's own user must be able to read it
	return os.WriteFile(filepath.Join(l.copy, markerFile), []byte(sha+"\n"), 0o644)
}

func git(dir string, args ...string) (string, error) {
	full := append(
		[]string{"-c", "commit.gpgsign=false", "-c", "advice.detachedHead=false"},
		args...)
	//nolint:gosec // git with arguments built here
	cmd := exec.CommandContext(context.Background(), "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=devsy branch merge", "GIT_AUTHOR_EMAIL=land@devsy.invalid",
		"GIT_COMMITTER_NAME=devsy branch merge", "GIT_COMMITTER_EMAIL=land@devsy.invalid")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if err != nil {
		return text, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, tail(text, 10))
	}
	return text, nil
}

func tail(text string, lines int) string {
	parts := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

func short(commit string) string {
	if len(commit) > 8 {
		return commit[:8]
	}
	return commit
}
