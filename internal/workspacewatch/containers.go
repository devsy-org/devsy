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
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/subprocess"
	"github.com/devsy-org/devsy/pkg/config"
)

const (
	eventsRestart = 10 * time.Second
	eventsHealthy = time.Second
	maxEventBytes = 64 << 10
)

type Runtime struct {
	Command string
	Env     []string
}

func (r Runtime) Key() string {
	return r.Command + "\x00" + strings.Join(r.Env, "\x00")
}

type ContainerEvent struct {
	Runtime  string
	RunnerID string
	ID       string
	Name     string
}

type subscription struct {
	cancel context.CancelFunc
	up     atomic.Bool
}

type Listener struct {
	Changed chan ContainerEvent

	active  map[string]*subscription
	workers sync.WaitGroup
}

func NewListener() *Listener {
	return &Listener{
		Changed: make(chan ContainerEvent),
		active:  map[string]*subscription{},
	}
}

func (l *Listener) Sync(ctx context.Context, runtimes map[string]Runtime) {
	for key, sub := range l.active {
		if _, ok := runtimes[key]; !ok {
			sub.cancel()
			delete(l.active, key)
		}
	}
	for key, runtime := range runtimes {
		if l.active[key] == nil {
			l.listen(ctx, key, runtime)
		}
	}
}

func (l *Listener) Close() {
	l.Sync(context.Background(), nil)
	l.workers.Wait()
}

func (l *Listener) Listening(key string) bool {
	sub := l.active[key]
	return sub != nil && sub.up.Load()
}

func (l *Listener) listen(ctx context.Context, key string, runtime Runtime) {
	ctx, cancel := context.WithCancel(ctx)
	sub := &subscription{cancel: cancel}
	l.active[key] = sub
	l.workers.Go(func() {
		for ctx.Err() == nil {
			l.follow(ctx, runtime, sub)
			select {
			case <-ctx.Done():
			case <-time.After(eventsRestart):
			}
		}
	})
}

type eventActor struct {
	ID         string
	Attributes map[string]string
}

func parseContainerEvent(line []byte, key string) (ContainerEvent, bool) {
	var event struct {
		Action, Status, ID, Name string
		Attributes               map[string]string
		Details                  eventActor
		Actor                    eventActor
	}
	if json.Unmarshal(line, &event) != nil || !stateChanged(cmp.Or(event.Action, event.Status)) {
		return ContainerEvent{}, false
	}
	return ContainerEvent{
		Runtime: key,
		RunnerID: cmp.Or(
			event.Actor.Attributes[config.DevcontainerIDLabel],
			event.Attributes[config.DevcontainerIDLabel],
			event.Details.Attributes[config.DevcontainerIDLabel],
		),
		ID:   cmp.Or(event.Actor.ID, event.ID),
		Name: cmp.Or(event.Actor.Attributes["name"], event.Name),
	}, true
}

func stateChanged(action string) bool {
	return slices.Contains([]string{
		"start", "die", "died", "stop", "destroy", "remove", "pause", "unpause", "restart",
	}, action)
}

func (l *Listener) follow(parent context.Context, runtime Runtime, sub *subscription) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext( //nolint:gosec // Run the configured container runtime.
		ctx, runtime.Command, "events", "--filter", "type=container", "--format", "{{json .}}",
	)
	cmd.Env = append(os.Environ(), runtime.Env...)
	cmd.WaitDelay = time.Second
	subprocess.OwnProcessGroup(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		_ = out.Close()
		return
	}

	events := make(chan ContainerEvent)
	go readEvents(ctx, bufio.NewReaderSize(out, maxEventBytes), runtime.Key(), events)
	l.forward(ctx, sub, events)
	sub.up.Store(false)
	cancel()
	_ = out.Close()
	for range events {
	}
	_ = cmd.Wait()
}

func readEvents(
	ctx context.Context,
	reader *bufio.Reader,
	key string,
	events chan<- ContainerEvent,
) {
	defer close(events)
	for {
		line, prefix, err := reader.ReadLine()
		if err != nil {
			return
		}
		if prefix {
			if !discardEvent(reader) {
				return
			}
			continue
		}
		if event, ok := parseContainerEvent(line, key); ok {
			select {
			case events <- event:
			case <-ctx.Done():
				return
			}
		}
	}
}

func discardEvent(reader *bufio.Reader) bool {
	for {
		_, prefix, err := reader.ReadLine()
		if !prefix || err != nil {
			return err == nil
		}
	}
}

func (l *Listener) forward(ctx context.Context, sub *subscription, events <-chan ContainerEvent) {
	healthy := time.NewTimer(eventsHealthy)
	defer healthy.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-healthy.C:
			sub.up.Store(true)
		case event, ok := <-events:
			if !ok || !l.notify(ctx, event) {
				return
			}
		}
	}
}

func (l *Listener) notify(ctx context.Context, event ContainerEvent) bool {
	select {
	case l.Changed <- event:
		return true
	case <-ctx.Done():
		return false
	}
}
