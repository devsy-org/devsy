package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/workspacemove"
)

type pairs map[string]string

func (p pairs) String() string { return fmt.Sprint(map[string]string(p)) }

func (p pairs) Set(value string) error {
	key, val, ok := strings.Cut(value, "=")
	if !ok {
		return fmt.Errorf("want key=value, got %q", value)
	}
	p[key] = val
	return nil
}

type options struct {
	journal string
	selects string
	source  string
	target  string
	helper  string
	crash   string
	cut     string
	cutAt   int64
	keep    bool
	pathMap pairs
	verify  pairs
	labels  pairs
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: movelab move|resume|abort|finish|status [flags]")
		os.Exit(2)
	}
	opts := options{pathMap: pairs{}, verify: pairs{}, labels: pairs{}}
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	flags.StringVar(&opts.journal, "journal", "move.json", "journal file")
	flags.StringVar(&opts.selects, "select", "", "label that selects the workspace's containers")
	flags.StringVar(&opts.source, "source", "", "DOCKER_HOST of the machine the workspace is on")
	flags.StringVar(&opts.target, "target", "", "DOCKER_HOST of the machine it moves to")
	flags.StringVar(&opts.helper, "helper-image", "debian:bookworm-slim",
		"image used to copy and check files")
	flags.StringVar(&opts.crash, "crash-before", "", "exit hard before this step (testing)")
	flags.StringVar(&opts.cut, "cut-step", "", "break the copy stream of this step (testing)")
	flags.Int64Var(
		&opts.cutAt,
		"cut-after",
		1<<20,
		"bytes after which --cut-step breaks the stream",
	)
	flags.BoolVar(&opts.keep, "keep-images", false,
		"send the original images and leave out changes made inside containers")
	flags.Var(opts.pathMap, "map", "folder on the source=folder on the target (repeatable)")
	flags.Var(opts.labels, "label",
		"with --keep-images: label=value to replace on containers that carry it (repeatable)")
	flags.Var(
		opts.verify,
		"verify",
		"container=shell command that must pass on the target (repeatable)",
	)
	_ = flags.Parse(os.Args[2:])

	os.Exit(execute(os.Args[1], opts))
}

func execute(verb string, opts options) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, verb, opts); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, verb string, opts options) error {
	journal, err := loadOrPlan(ctx, verb, opts)
	if err != nil {
		return err
	}
	err = apply(ctx, verb, newEngine(journal, opts))
	if errors.Is(err, errUnknownVerb) {
		return err
	}
	report(journal)
	return err
}

var errUnknownVerb = errors.New("unknown command")

func apply(ctx context.Context, verb string, engine *workspacemove.Engine) error {
	switch verb {
	case "move", "resume":
		return engine.Run(ctx)
	case "abort":
		return engine.Abort(ctx)
	case "finish":
		return engine.Finish(ctx)
	case "status":
		return nil
	}
	return errUnknownVerb
}

func newEngine(journal *workspacemove.Journal, opts options) *workspacemove.Engine {
	return &workspacemove.Engine{
		Journal:        journal,
		VerifyCommands: opts.verify,
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, time.Now().UTC().Format("15:04:05 ")+format+"\n", args...)
		},
		Hooks: workspacemove.Hooks{
			BeforeStep: func(name string) error {
				if name == opts.crash {
					os.Exit(137)
				}
				return nil
			},
			CutStream: func(name string) int64 {
				if name == opts.cut {
					return opts.cutAt
				}
				return 0
			},
		},
	}
}

func loadOrPlan(ctx context.Context, verb string, opts options) (*workspacemove.Journal, error) {
	if verb != "move" {
		return workspacemove.LoadJournal(opts.journal)
	}
	if _, err := os.Stat(opts.journal); err == nil {
		return nil, fmt.Errorf("%s exists: use resume, abort or finish", opts.journal)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return workspacemove.BuildPlan(ctx, workspacemove.PlanOptions{
		ID:          fmt.Sprintf("m%x", time.Now().UnixNano()),
		Selector:    opts.selects,
		Source:      workspacemove.Host{Name: "source", DockerHost: opts.source},
		Target:      workspacemove.Host{Name: "target", DockerHost: opts.target},
		HelperImage: opts.helper,
		PathMap:     opts.pathMap,
		JournalPath: opts.journal,
		KeepImages:  opts.keep,
		Labels:      opts.labels,
	})
}

func report(journal *workspacemove.Journal) {
	fmt.Printf("move %s: %s\n", journal.ID, journal.State)
	for _, step := range journal.Steps {
		mark := " "
		if step.Done {
			mark = "x"
		}
		fmt.Printf("  [%s] %s", mark, step.Name)
		if step.Bytes > 0 {
			fmt.Printf("  %.1f MB", float64(step.Bytes)/1e6)
		}
		fmt.Println()
	}
	for _, c := range journal.Containers {
		for _, process := range c.Processes {
			fmt.Printf("  was running in %s, not moved: %s\n", c.Name, strings.TrimSpace(process))
		}
	}
	for _, note := range journal.NotMoved {
		fmt.Printf("  not moved: %s\n", note)
	}
	if journal.LastError != "" {
		fmt.Printf("  last error: %s\n", journal.LastError)
	}
}
