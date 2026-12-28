package workspacewatch

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	eventsRestart = 10 * time.Second
	eventsSettle  = time.Second
)

type Runtime struct {
	Command string
	Env     []string
}

func (r Runtime) Key() string {
	return r.Command + "\x00" + strings.Join(r.Env, "\x00")
}

type Listener struct {
	Changed chan string

	mu   sync.Mutex
	seen map[string]bool
	up   map[string]bool
}

func NewListener() *Listener {
	return &Listener{
		Changed: make(chan string),
		seen:    map[string]bool{},
		up:      map[string]bool{},
	}
}

func (l *Listener) Listen(ctx context.Context, runtime Runtime) {
	key := runtime.Key()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen[key] {
		return
	}
	l.seen[key] = true
	go func() {
		for ctx.Err() == nil {
			l.follow(ctx, runtime)
			l.setUp(key, false)
			select {
			case <-ctx.Done():
			case <-time.After(eventsRestart):
			}
		}
	}()
}

func (l *Listener) Listening(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.up[key]
}

func (l *Listener) setUp(key string, up bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.up[key] = up
}

func stateChanged(line string) bool {
	var event struct {
		Action string
		Status string
	}
	if json.Unmarshal([]byte(line), &event) != nil {
		return false
	}
	return slices.Contains(
		[]string{
			"start", "die", "died", "stop", "destroy", "remove", "pause", "unpause", "restart",
		},
		cmp.Or(event.Action, event.Status),
	)
}

func (l *Listener) follow(ctx context.Context, runtime Runtime) {
	cmd := exec.CommandContext( //nolint:gosec // the command is the configured docker binary
		ctx, runtime.Command, "events", "--filter", "type=container", "--format", "{{json .}}",
	)
	cmd.Env = append(os.Environ(), runtime.Env...)
	cmd.WaitDelay = eventsSettle
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	defer func() { _ = cmd.Wait() }()

	exited := make(chan struct{})
	actions := make(chan string)
	go func() {
		defer close(exited)
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			select {
			case actions <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	l.forward(ctx, runtime.Key(), actions, exited)
}

func (l *Listener) forward(
	ctx context.Context,
	key string,
	actions <-chan string,
	exited <-chan struct{},
) {
	var settle <-chan time.Time
	healthy := time.After(eventsSettle)
	for {
		select {
		case <-ctx.Done():
			return
		case <-exited:
			return
		case <-healthy:
			l.setUp(key, true)
		case action := <-actions:
			settle = settleAfter(action, settle)
		case <-settle:
			settle = nil
			l.notify(ctx, key)
		}
	}
}

func settleAfter(action string, pending <-chan time.Time) <-chan time.Time {
	if pending != nil || !stateChanged(action) {
		return pending
	}
	return time.After(eventsSettle / 4)
}

func (l *Listener) notify(ctx context.Context, key string) {
	select {
	case l.Changed <- key:
	case <-ctx.Done():
	}
}
