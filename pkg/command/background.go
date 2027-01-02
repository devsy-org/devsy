package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/gofrs/flock"
)

type CreateCommand func() (*exec.Cmd, error)

type SupervisedStartOptions struct {
	Name            string
	OnStarted       func(ProcessRef) error
	Lease           *LaunchLease
	AtomicOwnership bool
	OnPrepared      func(string) error
}

// StartBackgroundOnce starts a background process, ensuring only one instance
// with the given commandName runs at a time. If a process is already running
// (determined by PID file), or the lock cannot be acquired, it returns nil.
//
// Process output is redirected to TMPDIR/commandName.streams unless the
// command already has Stdout/Stderr configured. The PID is recorded in
// TMPDIR/commandName.pid. These files are not cleaned up on exit.
func StartBackgroundOnce(commandName string, createCommand CreateCommand) error {
	return startOnce(commandName, "", createCommand)
}

func StartBackgroundOnceOn(commandName, listenHost string, createCommand CreateCommand) error {
	return startOnce(commandName, listenHost, createCommand)
}

func startOnce(commandName, listenHost string, createCommand CreateCommand) error {
	paths, err := resolveProcessPaths(commandName)
	if err != nil {
		return err
	}

	// Create a file-based lock to prevent multiple invocations of this function
	// before the process is created.
	fileLock := flock.New(paths.lockFile)
	locked, err := acquireStartLock(fileLock, listenHost)
	if err != nil {
		return fmt.Errorf("acquire lock: %w", err)
	} else if !locked {
		return nil
	}
	defer unlockProcess(fileLock, paths.lockFile)

	running, err := isProcessRunning(paths.pidFile)
	if err != nil {
		return err
	}
	if running {
		return sameListenHost(commandName, paths.pidFile+hostRecordSuffix, listenHost)
	}

	cmd, err := createCommand()
	if err != nil {
		return err
	}

	if err := recordListenHost(paths.pidFile+hostRecordSuffix, listenHost); err != nil {
		return err
	}
	return startCommand(cmd, paths.pidFile, paths.streamsFile)
}

func acquireStartLock(fileLock *flock.Flock, listenHost string) (bool, error) {
	if listenHost == "" {
		return fileLock.TryLock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), startLockTimeout)
	defer cancel()
	return fileLock.TryLockContext(ctx, startLockRetry)
}

const (
	hostRecordSuffix = ".host"
	unrecordedHost   = "0.0.0.0"
	startLockTimeout = 30 * time.Second
	startLockRetry   = 50 * time.Millisecond
)

func recordListenHost(record, listenHost string) error {
	if listenHost == "" {
		if err := os.Remove(record); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clear listen address: %w", err)
		}
		return nil
	}
	if err := os.WriteFile(record, []byte(listenHost), 0o600); err != nil {
		return fmt.Errorf("record listen address: %w", err)
	}
	return nil
}

func sameListenHost(commandName, record, listenHost string) error {
	if listenHost == "" {
		return nil
	}
	running := unrecordedHost
	if raw, err := os.ReadFile(filepath.Clean(record)); err == nil {
		running = string(raw)
	}
	if running != listenHost {
		return fmt.Errorf(
			"%s is already listening on %s, not %s: stop the workspace and start it again",
			commandName, running, listenHost,
		)
	}
	return nil
}

func unlockProcess(fileLock *flock.Flock, lockFile string) {
	if err := fileLock.Unlock(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to release lock %s: %v\n", lockFile, err)
	}
}

type processPaths struct {
	lockFile    string
	pidFile     string
	streamsFile string
}

func resolveProcessPaths(commandName string) (processPaths, error) {
	lockFile, err := config.DefaultPathManager().ProcessLockFile(commandName)
	if err != nil {
		return processPaths{}, fmt.Errorf("process lock file: %w", err)
	}
	pidFile, err := config.DefaultPathManager().ProcessPIDFile(commandName)
	if err != nil {
		return processPaths{}, fmt.Errorf("process pid file: %w", err)
	}
	streamsFile, err := config.DefaultPathManager().ProcessStreamsFile(commandName)
	if err != nil {
		return processPaths{}, fmt.Errorf("process streams file: %w", err)
	}
	return processPaths{lockFile: lockFile, pidFile: pidFile, streamsFile: streamsFile}, nil
}

// StartBackground starts a background process unconditionally, without any
// once-guard. Use this for commands that must run on every invocation (e.g.
// postAttachCommand which runs on every attach per the devcontainer spec).
func StartBackground(commandName string, createCommand CreateCommand) error {
	streamsFile, err := config.DefaultPathManager().ProcessStreamsFile(commandName)
	if err != nil {
		return fmt.Errorf("process streams file: %w", err)
	}

	cmd, err := createCommand()
	if err != nil {
		return err
	}

	return startDetached(cmd, "", streamsFile)
}

// StartSupervisedBackground starts a detached worker with an owned process
// tree and publishes its reference before the launch is considered complete.
func StartSupervisedBackground(opts SupervisedStartOptions, createCommand CreateCommand) error {
	if opts.Name == "" {
		return errors.New("supervised process name is required")
	}
	if opts.OnStarted == nil {
		return errors.New("supervised process publication callback is required")
	}
	streamsFile, err := config.DefaultPathManager().ProcessStreamsFile(opts.Name)
	if err != nil {
		return fmt.Errorf("process streams file: %w", err)
	}
	cmd, err := createCommand()
	if err != nil {
		return err
	}
	return startSupervisedDetached(cmd, opts, streamsFile)
}

func startCommand(cmd *exec.Cmd, pidFile, streamsFile string) error {
	return startDetached(cmd, pidFile, streamsFile)
}

func startDetached(cmd *exec.Cmd, pidFile, streamsFile string) error {
	streamsF, err := openStreamsFile(cmd, streamsFile)
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		closeFile(streamsF)
		return fmt.Errorf("start process: %w", err)
	}
	closeFile(streamsF)

	if pidFile != "" {
		if err := os.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("write pid file (process killed to prevent orphan): %w", err)
		}
	}

	_ = cmd.Process.Release()

	return nil
}

func startSupervisedDetached(cmd *exec.Cmd, opts SupervisedStartOptions, streamsFile string) error {
	streamsF, err := openStreamsFile(cmd, streamsFile)
	if err != nil {
		return err
	}
	if opts.Lease != nil {
		opts.Lease.attach(cmd)
	}
	release, err := startOwnedBackground(cmd, opts.Name, opts.AtomicOwnership, opts.OnPrepared)
	if err != nil {
		closeFile(streamsF)
		return fmt.Errorf("start process: %w", err)
	}
	defer release()
	closeFile(streamsF)
	pid := cmd.Process.Pid
	cleanup := func() {
		_ = abortSupervisedLaunch(pid, opts.Name)
		_ = cmd.Wait()
	}
	if err := opts.ownTree(pid); err != nil {
		cleanup()
		return fmt.Errorf("assign process tree ownership for pid %d: %w", pid, err)
	}
	ref, err := processRefForStartedProcess(pid, opts.Name)
	if err != nil {
		cleanup()
		return fmt.Errorf("capture process reference for pid %d: %w", pid, err)
	}
	if err := opts.OnStarted(ref); err != nil {
		_ = terminateProcessRef(ref)
		cleanup()
		return fmt.Errorf("publish process reference for pid %d: %w", pid, err)
	}
	if err := opts.resumeTree(pid); err != nil {
		_ = terminateProcessRef(ref)
		cleanup()
		return fmt.Errorf("resume process %d: %w", pid, err)
	}
	_ = cmd.Process.Release()
	return nil
}

func (o SupervisedStartOptions) ownTree(pid int) error {
	if o.AtomicOwnership {
		return nil
	}
	return ownProcessTree(pid, o.Name)
}

func (o SupervisedStartOptions) resumeTree(pid int) error {
	if o.AtomicOwnership {
		return nil
	}
	return resumeBackgroundTree(pid)
}

func isProcessRunning(pidFile string) (bool, error) {
	pid, err := os.ReadFile(pidFile) // #nosec G304: not user input
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("read pid file %s: %w", pidFile, err)
	}

	isRunning, err := IsRunning(string(pid))
	if err != nil {
		// PID file is corrupt or contains an invalid PID.
		// Treat as "not running" and clean up the stale file.
		_ = os.Remove(pidFile)
		return false, nil
	}

	return isRunning, nil
}

func openStreamsFile(cmd *exec.Cmd, streamsFile string) (*os.File, error) {
	if cmd.Stdout != nil || cmd.Stderr != nil {
		return nil, nil
	}
	f, err := os.Create(streamsFile) // #nosec G304: not user input
	if err != nil {
		return nil, err
	}
	if cmd.Stderr == nil {
		cmd.Stderr = f
	}
	if cmd.Stdout == nil {
		cmd.Stdout = f
	}
	return f, nil
}

func closeFile(f *os.File) {
	if f != nil {
		_ = f.Close()
	}
}
