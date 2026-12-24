package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

const group = "workspace"

type options struct {
	binary    string
	workspace string
	runs      int
}

type scenario struct {
	args    []string
	prepare []string
}

type result struct {
	command string
	median  time.Duration
	fastest time.Duration
}

func main() {
	var opts options
	flag.StringVar(&opts.binary, "binary", "devsy", "devsy binary to measure")
	flag.StringVar(&opts.workspace, "workspace", "",
		"started workspace to measure; it is stopped and started repeatedly")
	flag.IntVar(&opts.runs, "runs", 7, "runs per command")
	flag.Parse()

	if err := run(context.Background(), opts, os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func scenarios(workspace string) []scenario {
	list := []scenario{
		{args: []string{"--version"}},
		{args: []string{group, "list"}},
	}
	if workspace == "" {
		return list
	}
	up := []string{group, "up", workspace, "--ide", "none"}
	stop := []string{group, "stop", workspace}
	return append(list,
		scenario{args: []string{group, "status", workspace}},
		scenario{args: []string{group, "ssh", workspace, "--command", "true"}},
		scenario{args: up},
		scenario{args: stop, prepare: up},
		scenario{args: up, prepare: stop},
	)
}

func run(ctx context.Context, opts options, out io.Writer) error {
	if opts.runs < 1 {
		return errors.New("--runs must be at least 1")
	}
	var results []result
	for _, s := range scenarios(opts.workspace) {
		measured, err := measure(ctx, opts, s)
		if err != nil {
			return err
		}
		results = append(results, measured)
	}
	return report(out, results)
}

func measure(ctx context.Context, opts options, s scenario) (result, error) {
	samples := make([]time.Duration, 0, opts.runs)
	for range opts.runs {
		if s.prepare != nil {
			if err := invoke(ctx, opts.binary, s.prepare); err != nil {
				return result{}, err
			}
		}
		start := time.Now()
		if err := invoke(ctx, opts.binary, s.args); err != nil {
			return result{}, err
		}
		samples = append(samples, time.Since(start))
	}
	slices.Sort(samples)
	command := strings.Join(s.args, " ")
	if s.prepare != nil {
		command += " (after " + s.prepare[1] + ")"
	}
	return result{command: command, median: samples[len(samples)/2], fastest: samples[0]}, nil
}

func invoke(ctx context.Context, binary string, args []string) error {
	output, err := exec.CommandContext(ctx, binary, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w\n%s", binary, strings.Join(args, " "), err, output)
	}
	return nil
}

func report(out io.Writer, results []result) error {
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "COMMAND\tMEDIAN\tFASTEST")
	for _, r := range results {
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\n",
			r.command, r.median.Round(time.Millisecond), r.fastest.Round(time.Millisecond))
	}
	return table.Flush()
}
