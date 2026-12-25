package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	pendingFile = "hack/layout/pkg-pending.txt"
	toolDir     = "hack/movepkg/"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("expected packages to move, for example pkg/port")
	}
	tracked, err := trackedFiles(ctx)
	if err != nil {
		return err
	}
	moved, err := newMove(tracked, args)
	if err != nil {
		return err
	}
	if err := moved.files(ctx, tracked); err != nil {
		return err
	}
	changed, err := moved.references(ctx)
	if err != nil {
		return err
	}
	if err := moved.pending(); err != nil {
		return err
	}
	return format(ctx, changed)
}

func trackedFiles(ctx context.Context) ([]string, error) {
	out, err := exec.CommandContext(ctx, "git", "ls-files", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("list tracked files: %w", err)
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), nil
}

func format(ctx context.Context, files []string) error {
	files = slices.DeleteFunc(files, func(name string) bool { return path.Ext(name) != ".go" })
	if len(files) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, "golangci-lint", append([]string{"fmt"}, files...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func git(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func moveFile(ctx context.Context, from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
		return err
	}
	return git(ctx, "mv", from, to)
}

func readText(name string) (text string, ok bool, err error) {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	content, err := os.ReadFile(filepath.Clean(name))
	return string(content), err == nil && !strings.ContainsRune(string(content), 0), err
}
