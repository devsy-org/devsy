//go:build !windows

package agentcontainer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	agentd "github.com/devsy-org/devsy/internal/daemon/agent"
	config2 "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

const idleStopWatcherWait = 5 * time.Second

func holdAwake(
	ctx context.Context,
	info *provider2.ContainerWorkspaceInfo,
) (context.Context, func(), error) {
	if !info.StopOnIdle {
		return ctx, func() {}, nil
	}
	return agentd.StartActivityWriter(ctx, agentd.DefaultActivityInterval)
}

func applyIdleStop(idle agentd.IdleStop, timeout string) {
	if err := idle.SetPolicy(timeout); err != nil {
		log.Warnf("failed to set the inactivity timeout: %v", err)
		return
	}
	if timeout == "" {
		return
	}
	if !waitForWatcher(idle) {
		if err := replaceStartupBinary(os.Getenv(config2.EnvAgentPath)); err != nil {
			log.Warnf("failed to update the container's startup binary: %v", err)
		}
		log.Warnf(
			"the inactivity timeout is not active in this container yet; " +
				"run devsy workspace stop, then devsy workspace up. " +
				`It does not apply when "overrideCommand" is false`,
		)
		return
	}
	if parsed, err := time.ParseDuration(
		timeout,
	); err == nil &&
		parsed < agentd.MinIdleStopTimeout {
		log.Warnf(
			"inactivity timeout %s is too short, using %s",
			timeout,
			agentd.MinIdleStopTimeout,
		)
	}
}

func waitForWatcher(idle agentd.IdleStop) bool {
	deadline := time.Now().Add(idleStopWatcherWait)
	for !idle.Watching() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

func replaceStartupBinary(path string) error {
	if path == "" {
		return nil
	}
	current, err := os.Executable()
	if err != nil {
		return err
	}
	if sameFile(current, path) {
		return nil
	}
	temp, err := copyExecutable(current, filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp) }() // #nosec G703 -- temporary copy made above
	// #nosec G703 -- the path comes from the container's own Devsy configuration.
	return os.Rename(temp, path)
}

func sameFile(a, b string) bool {
	first, firstErr := os.Stat(a)
	second, secondErr := os.Stat(b) // #nosec G703 -- the container's own agent path
	return firstErr == nil && secondErr == nil && os.SameFile(first, second)
}

func copyExecutable(source, dir string) (string, error) {
	in, err := os.Open(source) // #nosec G304 -- this process's own executable
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	out, err := os.CreateTemp(dir, ".devsy-agent-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	// #nosec G302 -- the container user must be able to execute the agent.
	err = errors.Join(err, out.Chmod(0o755), out.Close())
	if err != nil {
		_ = os.Remove(out.Name()) // #nosec G703 -- temporary copy made above
		return "", err
	}
	return out.Name(), nil
}
