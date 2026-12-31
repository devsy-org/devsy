package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/compress"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/internal/subprocess"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

const DefaultInactivityTimeout = time.Minute * 20

func DecodeContainerWorkspaceInfo(
	workspaceInfoRaw string,
) (*provider2.ContainerWorkspaceInfo, string, error) {
	decoded, err := compress.Decompress(workspaceInfoRaw)
	if err != nil {
		return nil, "", fmt.Errorf("decode workspace info: %w", err)
	}

	workspaceInfo := &provider2.ContainerWorkspaceInfo{}
	err = json.Unmarshal([]byte(decoded), workspaceInfo)
	if err != nil {
		return nil, "", fmt.Errorf("parse workspace info: %w", err)
	}

	return workspaceInfo, decoded, nil
}

func DecodeWorkspaceInfo(workspaceInfoRaw string) (*provider2.AgentWorkspaceInfo, string, error) {
	decoded, err := compress.Decompress(workspaceInfoRaw)
	if err != nil {
		return nil, "", fmt.Errorf("decode workspace info: %w", err)
	}

	workspaceInfo := &provider2.AgentWorkspaceInfo{}
	err = json.Unmarshal([]byte(decoded), workspaceInfo)
	if err != nil {
		return nil, "", fmt.Errorf("parse workspace info: %w", err)
	}

	return workspaceInfo, decoded, nil
}

func readAgentWorkspaceInfo(
	agentFolder, context, id string,
) (*provider2.AgentWorkspaceInfo, error) {
	// get workspace folder
	workspaceDir, err := GetAgentWorkspaceDir(agentFolder, context, id)
	if err != nil {
		return nil, err
	}

	// parse agent workspace info
	return ParseAgentWorkspaceInfo(filepath.Join(workspaceDir, provider2.WorkspaceConfigFile))
}

func ParseAgentWorkspaceInfo(workspaceConfigFile string) (*provider2.AgentWorkspaceInfo, error) {
	// read workspace config
	//nolint:gosec // path is inside the agent layout
	out, err := os.ReadFile(workspaceConfigFile)
	if err != nil {
		return nil, err
	}

	// json unmarshal
	workspaceInfo := &provider2.AgentWorkspaceInfo{}
	err = json.Unmarshal(out, workspaceInfo)
	if err != nil {
		return nil, fmt.Errorf("parse workspace info: %w", err)
	}

	workspaceInfo.Origin = filepath.Dir(workspaceConfigFile)
	return workspaceInfo, nil
}

func ReadAgentWorkspaceInfo(
	agentFolder, context, id string,
) (bool, *provider2.AgentWorkspaceInfo, error) {
	log.Debugf(
		"starting to read agent workspace info: agentFolder=%s, context=%s, workspaceId=%s",
		agentFolder,
		context,
		id,
	)

	workspaceInfo, err := readAgentWorkspaceInfo(agentFolder, context, id)
	if err != nil && !errors.Is(err, ErrFindAgentHomeDir) && !errors.Is(err, os.ErrPermission) {
		log.Errorf(
			"failed to read agent workspace info: error=%v, agentFolder=%s, context=%s, workspaceId=%s",
			err,
			agentFolder,
			context,
			id,
		)
		return false, nil, err
	}

	logWorkspaceInfoReadError(err, agentFolder, context, id)

	// check if we need to become root
	log.Debug("checking if root privileges are required")
	shouldExit, err := rerunAsRoot(workspaceInfo)
	switch {
	case err != nil:
		return false, nil, fmt.Errorf("rerun as root: %w", err)
	case shouldExit:
		log.Debug("rerunning as root, exiting current process")
		return true, nil, nil
	case workspaceInfo == nil:
		log.Debug("no workspace info available and not rerunning as root")
		return false, nil, ErrFindAgentHomeDir
	}

	log.Debugf(
		"read agent workspace info: workspaceId=%s, driver=%s",
		workspaceInfo.Workspace.ID,
		workspaceInfo.Agent.Driver,
	)
	return false, workspaceInfo, nil
}

// ReadExistingAgentWorkspaceInfo reads already persisted workspace info and
// nothing else. Unlike ReadAgentWorkspaceInfo it never re-runs as root, probes
// Docker or invokes sudo, so a read-only history view cannot prompt for
// elevation or provision state. A missing or unreadable file is an error the
// caller reports as unavailable.
func ReadExistingAgentWorkspaceInfo(
	agentFolder, context, id string,
) (*provider2.AgentWorkspaceInfo, error) {
	return readAgentWorkspaceInfo(agentFolder, context, id)
}

func logWorkspaceInfoReadError(err error, agentFolder, context, id string) {
	if errors.Is(err, ErrFindAgentHomeDir) {
		log.Debugf(
			"agent home folder not found: agentFolder=%s, context=%s, workspaceId=%s",
			agentFolder,
			context,
			id,
		)
	}

	if errors.Is(err, os.ErrPermission) {
		log.Debugf(
			"permission denied reading workspace info: agentFolder=%s, context=%s, workspaceId=%s",
			agentFolder,
			context,
			id,
		)
	}
}

func WorkspaceInfo(
	workspaceInfoEncoded string,
) (bool, *provider2.AgentWorkspaceInfo, error) {
	return decodeWorkspaceInfoAndWrite(workspaceInfoEncoded, false, nil)
}

func WriteWorkspaceInfo(
	workspaceInfoEncoded string,
) (bool, *provider2.AgentWorkspaceInfo, error) {
	return WriteWorkspaceInfoAndDeleteOld(workspaceInfoEncoded, nil)
}

func WriteWorkspaceInfoAndDeleteOld(
	workspaceInfoEncoded string,
	deleteWorkspace func(replaced, replacement *provider2.AgentWorkspaceInfo) error,
) (bool, *provider2.AgentWorkspaceInfo, error) {
	return decodeWorkspaceInfoAndWrite(workspaceInfoEncoded, true, deleteWorkspace)
}

func decodeWorkspaceInfoAndWrite(
	workspaceInfoEncoded string,
	writeInfo bool,
	deleteWorkspace func(replaced, replacement *provider2.AgentWorkspaceInfo) error,
) (bool, *provider2.AgentWorkspaceInfo, error) {
	workspaceInfo, _, err := DecodeWorkspaceInfo(workspaceInfoEncoded)
	if err != nil {
		return false, nil, err
	}

	if shouldExit, err := rerunAsRoot(workspaceInfo); err != nil {
		return false, nil, fmt.Errorf("rerun as root: %w", err)
	} else if shouldExit {
		return true, nil, nil
	}

	workspaceDir, err := CreateAgentWorkspaceDir(
		workspaceInfo.Agent.DataPath,
		workspaceInfo.Workspace.Context,
		workspaceInfo.Workspace.ID,
	)
	if err != nil {
		return false, nil, fmt.Errorf("create workspace dir: %w", err)
	}

	workspaceConfig := filepath.Join(workspaceDir, provider2.WorkspaceConfigFile)
	if deleteWorkspace != nil {
		workspaceDir, err = handleStaleWorkspace(
			workspaceInfo, workspaceDir, workspaceConfig, deleteWorkspace,
		)
		if err != nil {
			return false, nil, err
		}
	}

	resolveContentFolder(workspaceInfo, workspaceDir)

	if err := persistWorkspaceInfo(writeInfo, workspaceConfig, workspaceInfo); err != nil {
		return false, nil, err
	}

	workspaceInfo.Origin = workspaceDir
	return false, workspaceInfo, nil
}

func persistWorkspaceInfo(
	writeInfo bool,
	workspaceConfig string,
	workspaceInfo *provider2.AgentWorkspaceInfo,
) error {
	if !writeInfo {
		return nil
	}
	if err := writeWorkspaceInfo(workspaceConfig, workspaceInfo); err != nil {
		return fmt.Errorf("write workspace info: %w", err)
	}
	return nil
}

// handleStaleWorkspace deletes a workspace whose persisted UID no longer
// matches the incoming one, then recreates the workspace dir. Returns the
// (possibly new) workspaceDir.
func handleStaleWorkspace(
	workspaceInfo *provider2.AgentWorkspaceInfo,
	workspaceDir, workspaceConfig string,
	deleteWorkspace func(replaced, replacement *provider2.AgentWorkspaceInfo) error,
) (string, error) {
	oldWorkspaceInfo, _ := ParseAgentWorkspaceInfo(workspaceConfig)
	if oldWorkspaceInfo == nil {
		return workspaceDir, nil
	}
	if oldWorkspaceInfo.Workspace.UID == workspaceInfo.Workspace.UID {
		workspaceInfo.WorkspaceWasExisting = true
		return workspaceDir, nil
	}

	log.Debugf(
		"delete old workspace: workspaceId=%s, oldUid=%s, newUid=%s",
		oldWorkspaceInfo.Workspace.ID,
		oldWorkspaceInfo.Workspace.UID,
		workspaceInfo.Workspace.UID,
	)
	if err := deleteWorkspace(oldWorkspaceInfo, workspaceInfo); err != nil {
		return "", fmt.Errorf("delete old workspace: %w", err)
	}

	newDir, err := CreateAgentWorkspaceDir(
		workspaceInfo.Agent.DataPath,
		workspaceInfo.Workspace.Context,
		workspaceInfo.Workspace.ID,
	)
	if err != nil {
		return "", fmt.Errorf("recreate workspace dir: %w", err)
	}

	// Clear so resolveContentFolder recomputes against the recreated dir.
	workspaceInfo.ContentFolder = ""
	return newDir, nil
}

// resolveContentFolder fills in workspaceInfo.ContentFolder, preferring a
// LocalFolder source when accessible.
func resolveContentFolder(
	workspaceInfo *provider2.AgentWorkspaceInfo,
	workspaceDir string,
) {
	if workspaceInfo.Workspace.Source.LocalFolder != "" {
		if _, err := os.Stat(workspaceInfo.WorkspaceOrigin); err == nil {
			workspaceInfo.ContentFolder = workspaceInfo.Workspace.Source.LocalFolder
		}
	}
	if workspaceInfo.ContentFolder != "" {
		return
	}

	// On the host, place the bind-mount source under the delete-stable
	// "contents" dir so its parent inode survives up -> delete -> up.
	if IsHostAgentInvocation(workspaceInfo.Agent.DataPath) {
		if contentDir, err := provider2.GetWorkspaceContentDir(
			workspaceInfo.Workspace.Context,
			workspaceInfo.Workspace.ID,
		); err == nil {
			workspaceInfo.ContentFolder = contentDir
			return
		}
	}

	workspaceInfo.ContentFolder = GetAgentWorkspaceContentDir(workspaceDir)
}

func CreateWorkspaceBusyFile(folder string) {
	filePath := filepath.Join(folder, config.WorkspaceBusyFile)
	_, err := os.Stat(filePath)
	if err == nil {
		return
	}

	_ = os.WriteFile(filePath, nil, 0o600)
}

func HasWorkspaceBusyFile(folder string) bool {
	filePath := filepath.Join(folder, config.WorkspaceBusyFile)
	//nolint:gosec // paths come from the internal agent layout
	_, err := os.Stat(filePath)
	return err == nil
}

func DeleteWorkspaceBusyFile(folder string) {
	_ = os.Remove(filepath.Join(folder, config.WorkspaceBusyFile))
}

// PersistAgentWorkspaceInfo writes the workspace info back to workspace.json
// under workspaceInfo.Origin.
func PersistAgentWorkspaceInfo(workspaceInfo *provider2.AgentWorkspaceInfo) error {
	if workspaceInfo == nil || workspaceInfo.Origin == "" {
		return errors.New("workspace origin is not set")
	}
	return writeWorkspaceInfo(
		filepath.Join(workspaceInfo.Origin, provider2.WorkspaceConfigFile),
		workspaceInfo,
	)
}

func writeWorkspaceInfo(file string, workspaceInfo *provider2.AgentWorkspaceInfo) error {
	// copy workspace info
	cloned := provider2.CloneAgentWorkspaceInfo(workspaceInfo)

	// never save cli options, except the identity labels exec needs
	if len(workspaceInfo.CLIOptions.IDLabels) > 0 {
		cloned.ExecIDLabels = slices.Clone(workspaceInfo.CLIOptions.IDLabels)
	}
	cloned.CLIOptions = provider2.CLIOptions{}
	cloned.LifecycleContainerID = ""

	// encode workspace info
	encoded, err := json.Marshal(cloned)
	if err != nil {
		return err
	}

	// write workspace config
	err = provider2.WriteFileAtomic(file, encoded, 0o600)
	if err != nil {
		return fmt.Errorf("write workspace config file: %w", err)
	}

	return nil
}

func rootNotRequired(workspaceInfo *provider2.AgentWorkspaceInfo) bool {
	return runtime.GOOS != "linux" || os.Getuid() == 0 ||
		(workspaceInfo != nil && workspaceInfo.Agent.Local == config.BoolTrue)
}

func rerunAsRoot(workspaceInfo *provider2.AgentWorkspaceInfo) (bool, error) {
	// check if root is required
	if rootNotRequired(workspaceInfo) {
		return false, nil
	}

	dockerRootRequired := isDockerRootRequired(workspaceInfo)

	// check if daemon needs to be installed
	agentRootRequired := workspaceInfo == nil || len(workspaceInfo.Agent.Exec.Shutdown) > 0

	// check if root required
	if !dockerRootRequired && !agentRootRequired {
		log.Debug("no root required, because neither docker nor agent daemon needs to be installed")
		return false, nil
	}

	// execute ourself as root
	binary, err := os.Executable()
	if err != nil {
		return false, err
	}

	// call ourself
	args := []string{"--preserve-env", binary}
	args = append(args, os.Args[1:]...)
	log.Debugf("re-run as root: command=%s", strings.Join(args, " "))
	//nolint:gosec // sudo args are built internally from fixed flags
	cmd := exec.Command(
		"sudo",
		args...) //nolint:gosec // sudo args are built internally from fixed flags
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err = cmd.Run()
	if err != nil {
		return false, err
	}

	return true, nil
}

func isDockerRootRequired(workspaceInfo *provider2.AgentWorkspaceInfo) bool {
	if workspaceInfo == nil {
		return false
	}
	if workspaceInfo.Agent.Driver != "" && workspaceInfo.Agent.Driver != provider2.DockerDriver {
		return false
	}

	rootRequired, err := dockerReachable(
		workspaceInfo.Agent.Docker.Path,
		workspaceInfo.Agent.Docker.Env,
	)
	if err != nil {
		log.Debugf("error trying to reach docker daemon: error=%v", err)
		return true
	}

	return rootRequired
}

type ExecRequest struct {
	User    string
	Command string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

type Exec func(ctx context.Context, req ExecRequest) error

type TunnelOptions struct {
	Exec               Exec
	RuntimeHealthCheck func(context.Context) error
	WorkspaceExec      bool
	User               string
	Stdin              io.Reader
	Stdout             io.Writer
	Stderr             io.Writer
	Timeout            time.Duration
	RemoteAgentPath    string
	DownloadURL        string
}

func Tunnel(ctx context.Context, opts TunnelOptions) error {
	remoteAgentPath := opts.RemoteAgentPath
	if remoteAgentPath == "" {
		remoteAgentPath = config.ContainerDevsyHelperLocation
	}

	if err := InjectAgent(ctx, &InjectOptions{
		Exec: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
			return opts.Exec(ctx, ExecRequest{
				User:    "root",
				Command: command,
				Stdin:   stdin,
				Stdout:  stdout,
				Stderr:  stderr,
			})
		},
		IsLocal:                     false,
		WorkspaceAgent:              true,
		RemoteAgentPath:             remoteAgentPath,
		DownloadURL:                 opts.DownloadURL,
		PreferDownloadFromRemoteUrl: new(false),
		Timeout:                     opts.Timeout,
		RuntimeHealthCheck:          opts.RuntimeHealthCheck,
	}); err != nil {
		return err
	}

	command := sshServerCommand(remoteAgentPath)
	if opts.WorkspaceExec {
		command += " --" + names.WorkspaceExec
	}
	user := opts.User
	if user == "" {
		user = "root"
	}

	log.Debugf("starting ssh server exec: user=%s", user)
	return ExecWithStartupWatchdog(ctx, opts.Exec, ExecRequest{
		User:    user,
		Command: command,
		Stdin:   opts.Stdin,
		Stdout:  opts.Stdout,
		Stderr:  opts.Stderr,
	}, ExecStartupWatchdogOptions{})
}

// sshServerCommand builds the remote command that runs the ssh-server
// subcommand at agentPath.
func sshServerCommand(agentPath string) string {
	args := []string{agentPath, "internal", "ssh-server", "--stdio"}
	args = append(args, log.ForwardFlagArgs()...)
	return shellescape.QuoteCommand(args)
}

func dockerReachable(dockerOverride string, envs map[string]string) (bool, error) {
	docker := "docker"
	if dockerOverride != "" {
		docker = dockerOverride
	}

	if !command.Exists(docker) {
		// if docker is overridden, we assume that there is an error as we don't know how to install the command provided
		if dockerOverride != "" {
			return false, fmt.Errorf("docker command %q not found", dockerOverride)
		}
		// we need root to install docker
		return true, nil
	}

	args := []string{"ps"}
	env := make([]string, 0, len(envs))
	for key, value := range envs {
		env = append(env, key+"="+value)
	}
	redactionEnv := append(os.Environ(), env...)
	result, err := subprocess.Run(context.Background(), docker, args, subprocess.Options{
		Env:      env,
		Redactor: secretmask.NewEnvironmentRedactor(redactionEnv),
	})
	if err != nil {
		return dockerPSError(docker, dockerOverride, result.DiagnosticOutput(), err)
	}

	return false, nil
}

// dockerPSError classifies a failed `docker ps`: a permission error on the
// default docker needs root to fix; anything else is returned to the caller.
func dockerPSError(docker, dockerOverride, details string, err error) (bool, error) {
	if strings.Contains(strings.ToLower(details+" "+err.Error()), "permission denied") &&
		dockerOverride == "" {
		return true, nil
	}
	if details != "" {
		return false, fmt.Errorf("%s ps: %s: %w", docker, details, err)
	}
	return false, fmt.Errorf("%s ps: %w", docker, err)
}
