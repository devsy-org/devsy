package tunnel

import (
	"slices"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

const rootUser = "root"

// RequiredIdentity is an OS identity the final SSH server must be running as
// before it serves anything.
type RequiredIdentity struct {
	UID int
	GID int
}

// ServerCommandOptions describes the final per-user `internal ssh-server`
// launched over the intermediate container client.
type ServerCommandOptions struct {
	Agent   provider.ProviderAgentConfig
	Workdir string
	// User is the account to run as. Empty or root runs as the intermediate
	// process's own user.
	User             string
	ReuseSSHAuthSock string
	// Require makes the server refuse to start unless its actual UID and GID
	// match, so SFTP and forwarding run under the verified identity.
	Require    *RequiredIdentity
	Session    string
	SessionNew bool
	Untracked  bool
	Token      string
}

// BuildSSHServerCommand returns the quoted command line that starts the
// final SSH server on stdio with activity tracking. A `su` transition is
// added only for a privileged runtime; a fixed non-root runtime keeps its own
// user and is held to Require instead.
func BuildSSHServerCommand(opts ServerCommandOptions) string {
	commandArgs := []string{
		opts.Agent.ContainerInstallPath(),
		"internal",
		"ssh-server",
		names.Flag(names.Stdio),
		names.Flag(names.Workdir),
		opts.Workdir,
	}
	if !opts.Untracked {
		commandArgs = slices.Insert(commandArgs, 3, names.Flag(names.TrackActivity))
	}
	if opts.ReuseSSHAuthSock != "" {
		log.Debug("reusing SSH_AUTH_SOCK")
		commandArgs = append(
			commandArgs,
			names.Flag(names.ReuseSSHAuthSock),
			opts.ReuseSSHAuthSock,
		)
	}
	if opts.Require != nil {
		commandArgs = append(commandArgs,
			names.FlagValue(names.RequireUID, itoa(opts.Require.UID)),
			names.FlagValue(names.RequireGID, itoa(opts.Require.GID)),
		)
	}
	if opts.Token != "" {
		commandArgs = append(commandArgs, names.Flag(names.Token), opts.Token)
	}
	commandArgs = append(commandArgs, sessionArgs(opts)...)
	commandArgs = append(commandArgs, log.ForwardFlagArgs()...)
	command := shellescape.QuoteCommand(commandArgs)
	if opts.User != "" && opts.User != rootUser && !opts.Agent.RunsFixedNonRootUser() {
		command = shellescape.QuoteCommand([]string{"su", "-c", command, opts.User})
	}

	return command
}

func sessionArgs(opts ServerCommandOptions) []string {
	if opts.Session == "" {
		return nil
	}
	args := []string{"--session", opts.Session}
	if opts.SessionNew {
		args = append(args, "--session-new")
	}
	return args
}
