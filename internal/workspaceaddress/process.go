package workspaceaddress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/blang/semver/v4"
	"github.com/devsy-org/devsy/internal/detach"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/config"
)

const (
	routerLockName  = "router.lock"
	routerStateName = "router.json"
	routerLogName   = "router.log"

	routerStartBudget = 20 * time.Second
	routerStartPoll   = 50 * time.Millisecond
	routerProbeBudget = 2 * time.Second
	routerExitBudget  = 5 * time.Second
	logTailBytes      = 4096
)

const (
	RouterCommand = "address-router"
	DefaultPort   = 15080
)

type routerState struct {
	Port    int    `json:"port"`
	Version string `json:"version"`
	Token   string `json:"token"`
}

type RunningRouter struct {
	Port      int
	Scheme    string
	Fallbacks map[string]int

	state routerState
}

type routerStarter func(ctx context.Context, port int) (<-chan error, error)

func (r Registry) statePath() string { return filepath.Join(r.dir, routerStateName) }

func (r Registry) probeRouter(ctx context.Context) (RunningRouter, bool) {
	var state routerState
	if err := readJSON(r.statePath(), &state); err != nil {
		return RunningRouter{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, routerProbeBudget)
	defer cancel()
	port := strconv.Itoa(state.Port)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+net.JoinHostPort("127.0.0.1", port), http.NoBody)
	if err != nil {
		return RunningRouter{}, false
	}
	request.Host = net.JoinHostPort(statusHostName, port)
	request.Header.Set(statusTokenHeader, state.Token)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request)
	if err != nil {
		return RunningRouter{}, false
	}
	defer func() { _ = response.Body.Close() }()
	var live liveRouter
	if response.StatusCode != http.StatusOK ||
		json.NewDecoder(response.Body).Decode(&live) != nil {
		return RunningRouter{}, false
	}
	return RunningRouter{
		Port: state.Port, Scheme: r.scheme(), Fallbacks: live.Fallbacks, state: state,
	}, true
}

func (r Registry) EnsureRouter(ctx context.Context, port int) (RunningRouter, error) {
	return r.ensureRouter(ctx, port, version.GetVersion(), r.spawnRouter)
}

func (r Registry) ensureRouter(
	ctx context.Context,
	port int,
	current string,
	start routerStarter,
) (RunningRouter, error) {
	running, ok := r.probeRouter(ctx)
	if ok && !olderVersion(running.state.Version, current) {
		return running, nil
	}
	if ok {
		if err := r.askToRetire(running.state); err != nil {
			return RunningRouter{}, err
		}
	}
	exited, err := start(ctx, port)
	if err != nil {
		return RunningRouter{}, err
	}
	return r.awaitRouter(ctx, port, current, exited)
}

func (r Registry) awaitRouter(
	ctx context.Context,
	port int,
	current string,
	exited <-chan error,
) (RunningRouter, error) {
	ctx, cancel := context.WithTimeout(ctx, routerStartBudget)
	defer cancel()
	for {
		running, ok := r.probeRouter(ctx)
		if ok && !olderVersion(running.state.Version, current) {
			return running, nil
		}
		select {
		case err := <-exited:
			if err != nil {
				return RunningRouter{}, r.startError(port, err)
			}
			exited = nil
		case <-ctx.Done():
			return RunningRouter{}, r.startError(port, ctx.Err())
		case <-time.After(routerStartPoll):
		}
	}
}

func (r Registry) startError(port int, cause error) error {
	logPath := filepath.Join(r.dir, routerLogName)
	reason := failureReason(logPath)
	if reason == "" {
		reason = cause.Error()
	}
	return fmt.Errorf("the address router did not start on port %d: %s\n"+
		"If another program or user has that port, choose another with: "+
		"devsy context set -o %s=<port>\nLog: %s",
		port, reason, config.ContextOptionWorkspaceAddressPort, logPath)
}

func failureReason(logPath string) string {
	line := lastLine(logPath)
	var entry struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(line), &entry) == nil && entry.Message != "" {
		return entry.Message
	}
	return line
}

func lastLine(path string) string {
	file, err := os.Open(path) // #nosec G304 -- path under the devsy state directory
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err == nil && info.Size() > logTailBytes {
		if _, err := file.Seek(-logTailBytes, io.SeekEnd); err != nil {
			return ""
		}
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return lines[len(lines)-1]
}

func (r Registry) askToRetire(seen routerState) error {
	return r.locked(func() error {
		var state routerState
		err := readJSON(r.statePath(), &state)
		if err == nil && state.Token != seen.Token {
			return nil
		}
		if err := os.Remove(r.statePath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("replace the older address router: %w", err)
		}
		return nil
	})
}

func olderVersion(running, current string) bool {
	old, oldErr := semver.ParseTolerant(running)
	latest, latestErr := semver.ParseTolerant(current)
	return oldErr == nil && latestErr == nil && old.LT(latest)
}

func (r Registry) spawnRouter(ctx context.Context, port int) (<-chan error, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate executable: %w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(r.dir, routerLogName),
		os.O_WRONLY|os.O_CREATE|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open router log: %w", err)
	}
	defer func() { _ = logFile.Close() }()

	command, err := detach.StartOutsideJob(func() *exec.Cmd {
		// #nosec G204 -- the current binary with fixed arguments
		command := exec.CommandContext(context.WithoutCancel(ctx), executable,
			"internal", RouterCommand, names.Flag(names.Port), strconv.Itoa(port))
		command.Stdout, command.Stderr = logFile, logFile
		return command
	})
	if err != nil {
		return nil, fmt.Errorf("start the address router: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	return exited, nil
}
