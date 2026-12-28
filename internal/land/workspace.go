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
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
)

const (
	defaultCheckLimit = 10 * time.Minute
	markerFile        = ".devsy-land"
	staleExit         = 97
	staleNotice       = "devsy-land: the workspace shows other files"
)

func (l *lander) workspaceID() string {
	sum := sha256.Sum256([]byte(l.dir))
	return "land-" + hex.EncodeToString(sum[:5])
}

func (l *lander) removeWorkspace(ctx context.Context) error {
	l.ready = false
	if l.req.Workspaces == nil {
		return nil
	}
	log, closeLog := l.openLog("workspace.log")
	defer closeLog()
	if err := l.req.Workspaces.Delete(ctx, l.workspaceID(), log); err != nil {
		return fmt.Errorf(
			"remove the workspace for the checks (see %s): %w",
			filepath.Join(l.dir, "logs", "workspace.log"),
			err,
		)
	}
	return nil
}

func (l *lander) dropWorkspace(ctx context.Context) {
	_ = l.removeWorkspace(ctx)
	l.log.Setup = ""
	_ = l.saveLog()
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
	tree, _ := git(l.scratch, "rev-parse", "-q", "--verify", l.exported+":.devcontainer")
	file, _ := git(l.scratch, "rev-parse", "-q", "--verify", l.exported+":.devcontainer.json")
	return fmt.Sprintf("%s %s trusted=%t", tree, file, l.req.Trust)
}

func (l *lander) workspace(ctx context.Context) error {
	if l.req.Workspaces == nil {
		return errors.New("no way to start a workspace for the checks")
	}
	setup := l.setup()
	if l.ready && l.log.Setup == setup {
		return nil
	}
	if !l.req.Fresh && l.log.Setup == setup && l.exec(ctx, "true", nil) == nil {
		l.ready = true
		return nil
	}
	return l.rebuild(ctx, setup)
}

func (l *lander) rebuild(ctx context.Context, setup string) error {
	if err := l.removeWorkspace(ctx); err != nil {
		return err
	}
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
		"test \"$(cat %s 2>/dev/null)\" = %s || { echo '%s'; exit %d; }\n%s",
		markerFile,
		l.exported,
		staleNotice,
		staleExit,
		command,
	)
}

func (l *lander) run(
	ctx context.Context,
	command, logFile string,
) (out string, code int, err error) {
	out, code, err = l.runOnce(ctx, command, logFile)
	if err == nil && stale(out, code) {
		if err := l.rebuild(ctx, l.setup()); err != nil {
			l.broken = err
			return err.Error(), -1, err
		}
		out, code, err = l.runOnce(ctx, command, logFile)
		if err == nil && stale(out, code) {
			err = errors.New("the workspace does not show the files that are being checked")
			l.broken = err
			return err.Error(), -1, err
		}
	}
	return out, code, err
}

func stale(out string, code int) bool {
	return code == staleExit && strings.Contains(out, staleNotice)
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
		l.dropWorkspace(context.WithoutCancel(ctx))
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
	if err := l.checkOut(sha); err != nil {
		return fmt.Errorf("copy the files for the checks: %w", err)
	}
	l.exported = sha
	return writeMarker(filepath.Join(l.copy, markerFile), sha)
}

func (l *lander) checkOut(sha string) error {
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(l.dir, "export-index")}
	if _, err := gitWith(l.scratch, index, "read-tree", sha); err != nil {
		return err
	}
	_, err := gitWith(l.scratch, index,
		"--work-tree="+l.copy, "checkout-index", "-a", "-f", "--prefix="+l.copy+"/")
	return err
}

func writeMarker(path, sha string) error {
	//nolint:gosec // the workspace's own user must be able to read it
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf(
			"the files to check contain %s, which devsy branch merge writes itself",
			markerFile,
		)
	}
	if err != nil {
		return err
	}
	_, err = file.WriteString(sha + "\n")
	return errors.Join(err, file.Close())
}

func git(dir string, args ...string) (string, error) {
	return gitWith(dir, nil, args...)
}

func gitWith(dir string, env []string, args ...string) (string, error) {
	full := append(
		[]string{"-c", "commit.gpgsign=false", "-c", "advice.detachedHead=false"},
		args...)
	//nolint:gosec // git with arguments built here
	cmd := exec.CommandContext(context.Background(), "git", full...)
	cmd.Dir = dir
	cmd.Env = append(gitEnvironment(),
		"GIT_AUTHOR_NAME=devsy branch merge", "GIT_AUTHOR_EMAIL=land@devsy.invalid",
		"GIT_COMMITTER_NAME=devsy branch merge", "GIT_COMMITTER_EMAIL=land@devsy.invalid")
	cmd.Env = append(cmd.Env, env...)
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

func gitEnvironment() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE",
			"GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_QUARANTINE_PATH", "GIT_GRAFT_FILE", "GIT_REPLACE_REF_BASE",
			"GIT_NO_REPLACE_OBJECTS", "GIT_SHALLOW_FILE", "GIT_PREFIX",
			"GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS":
			return true
		}
		return false
	})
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
