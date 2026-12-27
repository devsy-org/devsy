package framework

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/client"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

const (
	contextValue = "context"
)

var (
	flagResultFormat = names.Flag(names.ResultFormat)
	flagIDE          = names.Flag(names.IDE)
	flagDebug        = "--log-level=debug"
	flagCommand      = names.Flag(names.Command)
	flagTrust        = names.Flag(names.Trust)
)

var errProviderInUse = errors.New("provider is in use by a workspace")

const (
	formatJSON   = "json"
	cmdList      = "list"
	cmdGet       = "get"
	cmdDelete    = "delete"
	cmdCancel    = "cancel"
	cmdSSH       = "ssh"
	cmdProvider  = "provider"
	cmdWorkspace = "workspace"
	ideNone      = "none"
	cmdUse       = "use"
)

func (f *Framework) FindWorkspace(ctx context.Context, id string) (*provider2.Workspace, error) {
	list, err := f.DevsyListParsed(ctx)
	if err != nil {
		return nil, err
	}

	workspaceID := workspace.ToID(id)
	for _, w := range list {
		if w.ID == workspaceID {
			return w, nil
		}
	}

	return nil, fmt.Errorf("couldn't find workspace %s", workspaceID)
}

func (f *Framework) DevsyListParsed(ctx context.Context) ([]*provider2.Workspace, error) {
	raw, err := f.DevsyList(ctx)
	if err != nil {
		return nil, err
	}

	retList := []*provider2.Workspace{}
	err = json.Unmarshal([]byte(raw), &retList)
	if err != nil {
		return nil, err
	}

	return retList, nil
}

// DevsyList executes the `devsy list` command in the test framework.
func (f *Framework) DevsyList(ctx context.Context) (string, error) {
	listArgs := []string{cmdWorkspace, cmdList, flagResultFormat, formatJSON}

	out, _, err := f.ExecCommandCapture(ctx, listArgs)
	if err != nil {
		return "", fmt.Errorf("devsy list failed: %s", err.Error())
	}
	return out, nil
}

func (f *Framework) DevsyUpStreams(
	ctx context.Context,
	workspace string,
	additionalArgs ...string,
) (string, string, error) {
	upArgs := []string{cmdWorkspace, "up", flagTrust, flagDebug, flagIDE, ideNone, workspace}
	upArgs = append(upArgs, additionalArgs...)

	stdout, stderr, err := execWithDockerRetry(
		ctx,
		func(ctx context.Context) (string, string, error) {
			return f.ExecCommandCapture(ctx, upArgs)
		},
	)
	if err != nil {
		return stdout, stderr, fmt.Errorf("devsy up failed: %s", err.Error())
	}

	return stdout, stderr, nil
}

// DevsyUpStreamsRaw executes the `devsy up` command capturing stdout/stderr without
// injecting a default --ide flag, allowing callers to supply their own IDE selection.
func (f *Framework) DevsyUpStreamsRaw(
	ctx context.Context,
	workspace string,
	additionalArgs ...string,
) (string, string, error) {
	upArgs := []string{cmdWorkspace, "up", flagTrust, workspace}
	upArgs = append(upArgs, additionalArgs...)

	stdout, stderr, err := execWithDockerRetry(
		ctx,
		func(ctx context.Context) (string, string, error) {
			return f.ExecCommandCapture(ctx, upArgs)
		},
	)
	if err != nil {
		return stdout, stderr, fmt.Errorf("devsy up failed: %s", err.Error())
	}

	return stdout, stderr, nil
}

// DevsyUp executes the `devsy up` command in the test framework.
func (f *Framework) DevsyUpWithIDE(ctx context.Context, additionalArgs ...string) error {
	upArgs := []string{cmdWorkspace, "up", flagTrust, flagDebug}
	upArgs = append(upArgs, additionalArgs...)

	_, _, err := execWithDockerRetry(ctx, func(ctx context.Context) (string, string, error) {
		return f.ExecCommandCapture(ctx, upArgs)
	})
	if err != nil {
		return fmt.Errorf("devsy up failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyBuild(ctx context.Context, additionalArgs ...string) error {
	upArgs := []string{cmdWorkspace, "build", flagDebug}
	upArgs = append(upArgs, additionalArgs...)

	_, _, err := f.ExecCommandCapture(ctx, upArgs)
	if err != nil {
		return fmt.Errorf("devsy build failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyUp(ctx context.Context, additionalArgs ...string) error {
	upArgs := []string{cmdWorkspace, "up", flagTrust, flagDebug, flagIDE, ideNone}
	upArgs = append(upArgs, additionalArgs...)

	_, _, err := execWithDockerRetry(ctx, func(ctx context.Context) (string, string, error) {
		return f.ExecCommandCapture(ctx, upArgs)
	})
	if err != nil {
		return fmt.Errorf("devsy up failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyUpRecreate(ctx context.Context, additionalArgs ...string) error {
	upArgs := []string{
		cmdWorkspace,
		"up",
		flagTrust,
		names.Flag(names.Recreate),
		flagDebug,
		flagIDE,
		ideNone,
	}
	upArgs = append(upArgs, additionalArgs...)

	_, _, err := execWithDockerRetry(ctx, func(ctx context.Context) (string, string, error) {
		return f.ExecCommandCapture(ctx, upArgs)
	})
	if err != nil {
		return fmt.Errorf("devsy up --recreate failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyUpReset(ctx context.Context, additionalArgs ...string) error {
	upArgs := []string{
		cmdWorkspace,
		"up",
		flagTrust,
		names.Flag(names.Reset),
		flagDebug,
		flagIDE,
		ideNone,
	}
	upArgs = append(upArgs, additionalArgs...)

	_, _, err := execWithDockerRetry(ctx, func(ctx context.Context) (string, string, error) {
		return f.ExecCommandCapture(ctx, upArgs)
	})
	if err != nil {
		return fmt.Errorf("devsy up --reset failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsySSH(
	ctx context.Context,
	workspace string,
	command string,
) (string, error) {
	out, err := execWithSSHRetry(ctx, workspace, func(ctx context.Context) (string, string, error) {
		return f.ExecCommandCapture(
			ctx,
			[]string{cmdWorkspace, cmdSSH, workspace, flagCommand, command, flagDebug},
		)
	})
	if err != nil {
		return "", fmt.Errorf("devsy ssh failed: %s", err.Error())
	}
	return out, nil
}

// DevsySSHOnce performs a single SSH attempt. It is intended for readiness
// polling, where retrying inside the polling callback can outlive the polling
// window and consume the enclosing spec's deadline.
func (f *Framework) DevsySSHOnce(
	ctx context.Context,
	workspace string,
	command string,
) (string, error) {
	out, stderr, err := f.ExecCommandDiagnosticCapture(ctx, []string{
		cmdWorkspace, cmdSSH, workspace, flagCommand, command, flagDebug,
	})
	if err != nil {
		diagnostic := externalCommandDiagnostic(stderr)
		if strings.Contains(stderr, "AGENT_INJECTION_RUNTIME_UNAVAILABLE") ||
			strings.Contains(stderr, "PODMAN_ROOTFUL_RUNTIME_POISONED") {
			return "", fmt.Errorf(
				"SSH_RUNTIME_UNAVAILABLE: %w (stderr: %s)",
				errors.Join(docker.ErrRuntimeUnavailable, err),
				diagnostic,
			)
		}
		if stderr != "" {
			return "", fmt.Errorf("devsy ssh failed: %w (stderr: %s)", err, diagnostic)
		}
		return "", fmt.Errorf("devsy ssh failed: %w", err)
	}
	return out, nil
}

func (f *Framework) DevsySSHEchoTestString(ctx context.Context, workspace string) error {
	err := f.ExecCommandContaining(ctx, "mYtEsTsTrInG", []string{
		cmdWorkspace,
		cmdSSH,
		flagCommand,
		"echo 'bVl0RXNUc1RySW5H' | base64 -d",
		workspace,
	})
	if err != nil {
		return fmt.Errorf("devsy ssh failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyProviderOptionsCheckNamespaceDescription(
	ctx context.Context,
	provider, searchStr string,
) error {
	err := f.ExecCommandContaining(ctx, searchStr, []string{cmdProvider, cmdGet, provider})
	if err != nil {
		return fmt.Errorf(
			"did not found value %s in devsy provider options output. error: %s",
			searchStr,
			err.Error(),
		)
	}
	return nil
}

func (f *Framework) DevsyProviderList(ctx context.Context, extraArgs ...string) error {
	baseArgs := []string{cmdProvider, cmdList}
	err := f.ExecCommandStdout(ctx, append(baseArgs, extraArgs...))
	if err != nil {
		return fmt.Errorf("devsy provider list failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyProviderUse(
	ctx context.Context,
	provider string,
	extraArgs ...string,
) error {
	if len(extraArgs) > 0 {
		configureArgs := []string{cmdProvider, "init", provider}
		if err := f.ExecCommandStdout(ctx, append(configureArgs, extraArgs...)); err != nil {
			return fmt.Errorf("devsy provider init failed: %s", err.Error())
		}
	}
	useArgs := []string{cmdProvider, cmdUse, provider}
	if err := f.ExecCommandStdout(ctx, useArgs); err != nil {
		return fmt.Errorf("devsy provider use failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyStatus(
	ctx context.Context,
	extraArgs ...string,
) (client.WorkspaceStatus, error) {
	baseArgs := []string{cmdWorkspace, "status", flagResultFormat, formatJSON}
	baseArgs = append(baseArgs, extraArgs...)
	stdout, err := f.ExecCommandOutput(ctx, baseArgs)
	if err != nil {
		return client.WorkspaceStatus{}, fmt.Errorf("devsy status failed: %s", err.Error())
	}

	status := &client.WorkspaceStatus{}
	err = json.Unmarshal([]byte(stdout), status)
	if err != nil {
		return client.WorkspaceStatus{}, err
	}

	return *status, nil
}

func (f *Framework) DevsyStop(ctx context.Context, workspace string) error {
	baseArgs := []string{cmdWorkspace, "stop"}
	baseArgs = append(baseArgs, workspace)
	err := f.ExecCommandStdout(ctx, baseArgs)
	if err != nil {
		return fmt.Errorf("devsy stop failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyProviderAdd(ctx context.Context, args ...string) error {
	baseArgs := []string{cmdProvider, "add"}
	baseArgs = append(baseArgs, args...)
	if err := seedProviderDownloadCache(); err != nil {
		return fmt.Errorf("devsy provider add failed: %w", err)
	}
	capture := func(ctx context.Context) (string, string, error) {
		return f.ExecCommandDiagnosticCapture(ctx, baseArgs)
	}
	stderr, err := execWithProviderAddRetry(ctx, capture)
	if err != nil {
		if strings.Contains(stderr, "already exists") {
			providerName := providerNameFromAddArgs(args)
			if deleteErr := f.DevsyProviderDelete(ctx, providerName); deleteErr != nil {
				return fmt.Errorf(
					"devsy provider add failed: existing provider %q could not be removed: %w",
					providerName,
					deleteErr,
				)
			}

			stderr, err = execWithProviderAddRetry(ctx, capture)
		}
	}
	if err != nil {
		return fmt.Errorf(
			"devsy provider add failed: %w: %s",
			err,
			externalCommandDiagnostic(stderr),
		)
	}
	return nil
}

// DevsyProviderAddDocker adds a docker provider called name, using podman as
// DOCKER_PATH when DOCKER_HOST points at a podman socket.
func (f *Framework) DevsyProviderAddDocker(ctx context.Context, name string) error {
	if strings.Contains(os.Getenv("DOCKER_HOST"), "podman") {
		return f.DevsyProviderAdd(ctx, "docker", "--name", name, "--option=DOCKER_PATH=podman")
	}
	return f.DevsyProviderAdd(ctx, "docker", "--name", name)
}

func providerNameFromAddArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--name" {
			return args[i+1]
		}
	}

	providerSource := args[0]
	providerConfigRaw, err := os.ReadFile( // #nosec G304 -- test provider source path
		providerSource,
	)
	if err == nil {
		providerConfig, parseErr := provider2.ParseProvider(bytes.NewReader(providerConfigRaw))
		if parseErr == nil {
			return providerConfig.Name
		}
	}

	return providerSource
}

func (f *Framework) DevsyProviderDelete(ctx context.Context, args ...string) error {
	baseArgs := []string{cmdProvider, cmdDelete}
	baseArgs = append(baseArgs, args...)
	_, stderr, err := f.ExecCommandDiagnosticCapture(ctx, baseArgs)
	if err != nil {
		if strings.Contains(stderr, "because workspace") {
			return fmt.Errorf("%w: %s", errProviderInUse, externalCommandDiagnostic(stderr))
		}
		return err
	}

	return nil
}

// DevsyProviderRename executes the `devsy provider rename` command in the test framework.
func (f *Framework) DevsyProviderRename(
	ctx context.Context,
	oldName, newName string,
	args ...string,
) error {
	baseArgs := []string{cmdProvider, "rename", oldName, newName}
	baseArgs = append(baseArgs, args...)
	err := f.ExecCommandStdout(ctx, baseArgs)
	if err != nil {
		return fmt.Errorf("devsy provider rename failed: %s", err.Error())
	}

	return nil
}

// DevsyRename executes the `devsy rename` command in the test framework.
func (f *Framework) DevsyRename(
	ctx context.Context,
	oldName, newName string,
	args ...string,
) error {
	baseArgs := []string{cmdWorkspace, "rename", oldName, newName}
	baseArgs = append(baseArgs, args...)
	err := f.ExecCommandStdout(ctx, baseArgs)
	if err != nil {
		return fmt.Errorf("devsy rename failed: %s", err.Error())
	}

	return nil
}

func (f *Framework) DevsyWorkspaceEdit(
	ctx context.Context,
	id string,
	args ...string,
) error {
	baseArgs := []string{cmdWorkspace, "edit", id}
	baseArgs = append(baseArgs, args...)
	err := f.ExecCommandStdout(ctx, baseArgs)
	if err != nil {
		return fmt.Errorf("devsy workspace edit failed: %s", err.Error())
	}

	return nil
}

// DevsyProviderOptionsJSON executes `devsy provider get --result-format json` and returns the raw JSON.
func (f *Framework) DevsyProviderOptionsJSON(
	ctx context.Context,
	providerName string,
) (string, error) {
	args := []string{cmdProvider, cmdGet, providerName, flagResultFormat, formatJSON}
	stdout, _, err := f.ExecCommandCapture(ctx, args)
	if err != nil {
		return "", fmt.Errorf("devsy provider options failed: %s", err.Error())
	}
	return stdout, nil
}

func (f *Framework) DevsyProviderSetSource(ctx context.Context, args ...string) error {
	baseArgs := []string{cmdProvider, "set-source"}
	baseArgs = append(baseArgs, args...)
	err := f.ExecCommandStdout(ctx, baseArgs)
	if err != nil {
		return fmt.Errorf("devsy provider set-source failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyMachineCreate(ctx context.Context, args []string) error {
	baseArgs := []string{"machine", "create"}
	baseArgs = append(baseArgs, args...)
	err := f.ExecCommandStdout(ctx, baseArgs)
	if err != nil {
		return fmt.Errorf("devsy machine create failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyMachineDelete(ctx context.Context, args []string) error {
	baseArgs := []string{"machine", cmdDelete}
	baseArgs = append(baseArgs, args...)
	err := f.ExecCommandStdout(ctx, baseArgs)
	if err != nil {
		return fmt.Errorf("devsy machine delete failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyWorkspaceStop(ctx context.Context, extraArgs ...string) error {
	baseArgs := []string{cmdWorkspace, "stop"}
	baseArgs = append(baseArgs, extraArgs...)
	return f.ExecCommandStdout(ctx, baseArgs)
}

// DevsyWorkspaceTaskCancel cancels a detached workspace operation.
func (f *Framework) DevsyWorkspaceTaskCancel(ctx context.Context, taskID string) error {
	return f.ExecCommandStdout(ctx, []string{cmdWorkspace, "operation", cmdCancel, taskID})
}

// DevsyWorkspaceTaskList returns the raw `workspace operation list` JSON states.
func (f *Framework) DevsyWorkspaceTaskList(ctx context.Context) (string, error) {
	return f.ExecCommandOutput(ctx,
		[]string{cmdWorkspace, "operation", cmdList, flagResultFormat, formatJSON})
}

func (f *Framework) DevsyWorkspaceDelete(
	ctx context.Context,
	workspace string,
	extraArgs ...string,
) error {
	baseArgs := []string{
		cmdWorkspace,
		cmdDelete,
		workspace,
		names.Flag(names.IgnoreNotFound),
	}
	baseArgs = append(baseArgs, extraArgs...)

	return f.ExecCommandStdout(ctx, baseArgs)
}

// DetachedCleanupContext bounds cleanup work to timeout without inheriting
// parent's cancellation. Ginkgo cleanup may run after the spec context has
// expired, and inheriting that cancellation silently skips the cleanup.
func DetachedCleanupContext(
	parent context.Context,
	timeout time.Duration,
) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), timeout)
}

// CleanupWorkspace deletes workspace under a DetachedCleanupContext.
func (f *Framework) CleanupWorkspace(ctx context.Context, workspace string) error {
	cleanupCtx, cancel := DetachedCleanupContext(ctx, time.Minute)
	defer cancel()
	err := f.DevsyWorkspaceDelete(cleanupCtx, workspace)
	if err != nil {
		fmt.Fprintf(
			os.Stderr,
			"CleanupWorkspace failed for %s: %v (cleanup context err: %v)\n",
			workspace,
			err,
			cleanupCtx.Err(),
		)
	}
	return err
}

func (f *Framework) SetupGPG(tmpDir string) error {
	if _, err := exec.LookPath("gpg"); err != nil {
		if installErr := exec.Command("sudo", "apt-get", "install", "gnupg2", "-y").
			Run(); installErr != nil {
			return fmt.Errorf("gpg not found and failed to install gnupg2: %w", installErr)
		}
	}

	// #nosec G204 -- gpg with fixed arguments for test GPG key setup
	if err := exec.Command("gpg", "--import", filepath.Join(tmpDir, "gpg-public.key")).
		Run(); err != nil {
		return fmt.Errorf("failed to import gpg public key: %w", err)
	}

	// #nosec G204 -- gpg with fixed arguments for test GPG key setup
	if err := exec.Command("gpg", "--import", filepath.Join(tmpDir, "gpg-private.key")).
		Run(); err != nil {
		return fmt.Errorf("failed to import gpg private key: %w", err)
	}

	if err := exec.Command("gpgconf", "--kill", "gpg-agent").Run(); err != nil {
		return fmt.Errorf("failed to kill gpg-agent: %w", err)
	}

	if err := exec.Command("gpg-agent", "--homedir", "$HOME/.gnupg", "--use-standard-socket", "--daemon").
		Run(); err != nil {
		return fmt.Errorf("failed to start gpg-agent: %w", err)
	}

	return exec.Command("gpg", "-k").Run()
}

func ImportGpgKey(privateKeyPath string) error {
	// #nosec G204 -- test imports a controlled key path
	out, err := exec.Command("gpg", "--batch", "--import", privateKeyPath).CombinedOutput()
	if err != nil {
		return fmt.Errorf(
			"import gpg private key: %s: %w",
			externalCommandDiagnostic(string(out)),
			err,
		)
	}
	if out, err := exec.Command("gpg-connect-agent", "/bye").CombinedOutput(); err != nil {
		return fmt.Errorf("start gpg-agent: %s: %w", externalCommandDiagnostic(string(out)), err)
	}
	return nil
}

func (f *Framework) DevsySSHGpgSecretKeyForwarded(
	ctx context.Context,
	workspace, expectedFingerprint string,
) error {
	stdout, _, err := f.ExecCommandDiagnosticCapture(ctx, []string{
		cmdWorkspace,
		cmdSSH,
		names.Flag(names.AgentForwarding),
		names.Flag(names.SSHGPGForwarding),
		flagCommand,
		"gpg --list-secret-keys --with-colons 2>/dev/null",
		workspace,
	})
	if err != nil {
		return fmt.Errorf("list secret keys in container: %w", err)
	}
	if !strings.Contains(stdout, expectedFingerprint) {
		return fmt.Errorf(
			"gpg agent forwarding failed: secret key %s not reachable in container, got: %q",
			expectedFingerprint,
			externalCommandDiagnostic(stdout),
		)
	}
	return nil
}

func (f *Framework) DevsyPortTest(ctx context.Context, port string, workspace string) error {
	_, err := execWithSSHRetry(ctx, workspace, func(ctx context.Context) (string, string, error) {
		return f.ExecCommandCapture(
			ctx,
			[]string{cmdWorkspace, cmdSSH, names.Flag(names.ForwardPorts), port, workspace},
		)
	})
	return err
}

func (f *Framework) DevsyProviderFindOption(
	ctx context.Context,
	provider string,
	searchStr string,
	extraArgs ...string,
) error {
	baseArgs := []string{cmdProvider, cmdGet, provider}
	err := f.ExecCommandStdout(ctx, append(baseArgs, extraArgs...))
	if err != nil {
		return fmt.Errorf("devsy provider get failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyContextCreate(
	ctx context.Context,
	name string,
	extraArgs ...string,
) error {
	baseArgs := []string{contextValue, "create", name}
	err := f.ExecCommandStdout(ctx, append(baseArgs, extraArgs...))
	if err != nil {
		return fmt.Errorf("devsy context create failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyContextUse(ctx context.Context, name string, extraArgs ...string) error {
	baseArgs := []string{contextValue, cmdUse, name}
	err := f.ExecCommandStdout(ctx, append(baseArgs, extraArgs...))
	if err != nil {
		return fmt.Errorf("devsy context use failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyContextDelete(
	ctx context.Context,
	name string,
	extraArgs ...string,
) error {
	baseArgs := []string{contextValue, cmdDelete, name}
	err := f.ExecCommandStdout(ctx, append(baseArgs, extraArgs...))
	if err != nil {
		return fmt.Errorf("devsy context delete failed: %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyIDEUse(ctx context.Context, ide string, extraArgs ...string) error {
	baseArgs := []string{"ide", cmdUse, ide}
	err := f.ExecCommandStdout(ctx, append(baseArgs, extraArgs...))
	if err != nil {
		return fmt.Errorf("devsy ide use failed %s", err.Error())
	}
	return nil
}

func (f *Framework) DevsyLogs(ctx context.Context, workspace string) (string, error) {
	args := []string{cmdWorkspace, "logs", workspace}
	stdout, _, err := f.ExecCommandCapture(ctx, args)
	if err != nil {
		return "", fmt.Errorf("devsy logs failed: %s", err.Error())
	}
	return stdout, nil
}

func (f *Framework) DevsyIDEList(ctx context.Context, extraArgs ...string) (string, error) {
	baseArgs := []string{"ide", cmdList}
	return f.ExecCommandOutput(ctx, append(baseArgs, extraArgs...))
}

// SetupDockerProvider creates a new framework, removes any existing docker provider,
// adds a fresh one with the given docker path, and sets it as the active provider.
func SetupDockerProvider(binDir, dockerPath string) (*Framework, error) {
	f := NewDefaultFramework(binDir)
	setupCtx, cancel := context.WithTimeout(context.Background(), TimeoutModerate())
	defer cancel()

	_ = f.DevsyProviderDelete(setupCtx, "docker")
	if err := f.DevsyProviderAdd(
		setupCtx,
		"docker",
		"-o",
		"DOCKER_PATH="+dockerPath,
	); err != nil {
		// The shared default Docker provider may be referenced by an existing
		// workspace. It is safe to reuse only for the standard Docker setup;
		// custom runtime setups must still fail rather than inherit stale state.
		if dockerPath == "docker" && errors.Is(err, errProviderInUse) {
			return f, f.DevsyProviderUse(setupCtx, "docker")
		}
		return nil, fmt.Errorf("failed to add docker provider: %w", err)
	}
	return f, f.DevsyProviderUse(setupCtx, "docker")
}
