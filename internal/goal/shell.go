package goal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const killGrace = 5 * time.Second

type result struct {
	Exit   int
	Output string
}

func (r result) lastLine() string {
	lines := strings.Split(strings.TrimSpace(r.Output), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

type command struct {
	dir     string
	env     []string
	run     string
	logPath string
	timeout time.Duration
}

func writeLog(path, header string, output []byte) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return writeEvidence(path, append([]byte(header), output...))
}

var gitLocation = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_PREFIX",
}

func cleanEnv() []string {
	var kept []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(gitLocation, name) {
			kept = append(kept, entry)
		}
	}
	return kept
}

func runShell(parent context.Context, c command) (result, error) {
	ctx, cancel := context.WithTimeout(parent, c.timeout)
	defer cancel()
	//nolint:gosec // running project and agent commands is the job
	cmd := exec.CommandContext(ctx, "sh", "-c", c.run)
	cmd.Dir = c.dir
	cmd.Env = append(cleanEnv(), c.env...)
	cmd.WaitDelay = killGrace
	ownProcessGroup(cmd)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	res := result{Output: buf.String()}
	if logErr := writeLog(c.logPath, fmt.Sprintf("$ %s\n", c.run), buf.Bytes()); logErr != nil {
		return res, logErr
	}
	if parentErr := parent.Err(); parentErr != nil {
		return res, parentErr
	}
	if ctx.Err() != nil {
		res.Exit = -1
		res.Output += "\ntimed out after " + c.timeout.String()
		return res, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		res.Exit = exitErr.ExitCode()
		return res, nil
	}
	return res, err
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	return gitEnv(ctx, dir, nil, args...)
}

func gitEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	out, err := gitRaw(ctx, dir, env, args...)
	return strings.TrimSpace(out), err
}

func gitTransport(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := isolatedGitCommand(ctx, dir, env, args...)
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("git transport failed: %w", err)
	}
	return string(out), nil
}

func gitRaw(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	return gitOutput(gitCommand(ctx, dir, env, args...))
}

func isolatedGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	out, err := gitOutput(isolatedGitCommand(ctx, dir, env, args...))
	return strings.TrimSpace(out), err
}

func isolatedGitCommand(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := gitCommand(ctx, dir, nil, append([]string{
		"-c", "safe.directory=*", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.fsmonitor=false", "-c", "http.followRedirects=false",
	}, args...)...)
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		return strings.HasPrefix(entry, "GIT_")
	})
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

func gitOutput(cmd *exec.Cmd) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf(
			"git %s: %w: %s",
			strings.Join(cmd.Args[1:], " "),
			err,
			strings.TrimSpace(stderr.String()),
		)
	}
	return stdout.String(), nil
}

func gitCommand(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // git with arguments built here
	cmd.Dir = dir
	cmd.Env = append(
		cleanEnv(),
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=safe.directory",
		"GIT_CONFIG_VALUE_0=*",
	)
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // an evidence file named by the loop
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyRoot(src fs.FS, dst string) error {
	return fs.WalkDir(src, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dst, filepath.FromSlash(name))
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := fs.ReadFile(src, name)
		if err != nil {
			return err
		}
		return writeEvidence(target, data)
	})
}

func matchesAny(file string, patterns []string) bool {
	for _, pattern := range patterns {
		if strings.HasSuffix(pattern, "/") && strings.HasPrefix(file, pattern) {
			return true
		}
		if file == pattern {
			return true
		}
		if ok, _ := filepath.Match(pattern, file); ok {
			return true
		}
		if ok, _ := filepath.Match(pattern, filepath.Base(file)); ok {
			return true
		}
	}
	return false
}
