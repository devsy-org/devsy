package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
)

type wslgTests struct {
	dir    string
	runner commandRunner
	out    io.Writer
	errOut io.Writer
}

const (
	wslgTestMode    = "test"
	wslgTestVerbose = "-test.v"
)

var wslgPackages = [...]string{"internal/wslg", "internal/compose"}

func wslgCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "build" && args[0] != wslgTestMode) {
		_, _ = fmt.Fprintln(stderr, "usage: ci wslg <build|test> (requires RUNNER_TEMP)")
		return 2
	}
	temp := os.Getenv("RUNNER_TEMP")
	if !filepath.IsAbs(temp) {
		_, _ = fmt.Fprintln(stderr, "wslg: RUNNER_TEMP must be an absolute path")
		return 2
	}
	tests := wslgTests{filepath.Join(temp, "devsy-wslg-tests"), execRunner{}, stdout, stderr}
	run := tests.build
	if args[0] == wslgTestMode {
		run = tests.test
	}
	if err := run(context.Background()); err != nil {
		_, _ = fmt.Fprintf(stderr, "wslg: %v\n", err)
		return 1
	}
	return 0
}

func (w wslgTests) exec(ctx context.Context, cmd commandSpec) error {
	cmd.Stdout, cmd.Stderr = w.out, w.errOut
	return w.runner.Run(ctx, cmd)
}

func (w wslgTests) build(ctx context.Context) error {
	if err := os.MkdirAll(w.dir, 0o700); err != nil {
		return err
	}
	if err := w.exec(ctx, commandSpec{Name: "go", Args: []string{"mod", "download"}}); err != nil {
		return err
	}
	args := []string{wslgTestMode, "-c", "-o", w.dir}
	for _, pkg := range wslgPackages {
		args = append(args, "./"+pkg)
	}
	return w.exec(ctx, commandSpec{Name: "go", Args: args})
}

func (w wslgTests) test(ctx context.Context) error {
	if err := w.exec(
		ctx,
		commandSpec{Name: "docker", Args: []string{"compose", "version"}},
	); err != nil {
		return err
	}
	suffix := ".test"
	if runtime.GOOS == osWindows {
		suffix += ".exe"
	}
	var failures error
	for _, pkg := range wslgPackages {
		failures = errors.Join(failures, w.exec(ctx, commandSpec{
			Name: filepath.Join(w.dir, path.Base(pkg)+suffix),
			Dir:  filepath.FromSlash(pkg),
			Args: []string{
				"-test.count=1",
				wslgTestVerbose,
				"-test.timeout=3m",
				"-test.run=^TestWSLg",
				"-test.paniconexit0",
			},
		}))
	}
	return failures
}
