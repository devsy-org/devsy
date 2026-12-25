package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func git(dir string, args ...string) (string, error) {
	full := append([]string{
		"-c", "commit.gpgsign=false",
		"-c", "user.name=teamplan",
		"-c", "user.email=teamplan@localhost",
		"-c", "advice.detachedHead=false",
		"-c", "safe.directory=*",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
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

func runShell(ctx context.Context, dir, command string, env []string, logFile string, pidFile ...string) (string, int, error) {
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		return "", -1, err
	}
	for _, file := range pidFile {
		_ = os.WriteFile(file, []byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
		defer os.Remove(file)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		err = ctx.Err()
	}
	if logFile != "" {
		f, openErr := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if openErr == nil {
			fmt.Fprintf(f, "$ %s\n%s\n", command, out.String())
			_ = f.Close()
		}
	}
	code := 0
	if err != nil {
		code = -1
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
			err = nil
		}
	}
	return out.String(), code, err
}

func killLeftovers(dir string) int {
	files, _ := filepath.Glob(filepath.Join(dir, "*.pid"))
	killed := 0
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 {
			if syscall.Kill(-pid, syscall.SIGKILL) == nil {
				killed++
			}
		}
		_ = os.Remove(file)
	}
	return killed
}
