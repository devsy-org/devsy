package cmdinternal

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/gpg"
	"github.com/devsy-org/devsy/internal/ide/opener"
	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/devsy-org/devsy/pkg/config"
	pkglog "github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// BrowserTunnelCmd holds the browser-tunnel helper flags.
type BrowserTunnelCmd struct {
	*flags.GlobalFlags

	Workspace          string
	TargetURL          string
	AuthSockID         string
	ForwardPorts       bool
	ExtraPorts         []string
	User               string
	GitSSHSigningKey   string
	GPGAgentForwarding bool
	InheritListeners   []string
	// OpenBrowser tells the helper to probe TargetURL and open the host
	// browser once the listener accepts. The parent CLI exits in
	// milliseconds after spawning the helper, so the auto-open must be
	// owned by this long-lived process.
	OpenBrowser bool
}

// NewBrowserTunnelCmd creates a new browser-tunnel helper command.
func NewBrowserTunnelCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &BrowserTunnelCmd{GlobalFlags: globalFlags}
	c := &cobra.Command{
		Use:    "browser-tunnel",
		Short:  "Runs a long-lived browser IDE tunnel in the background",
		Hidden: true,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	cliflags.Add(
		c,
		cliflags.String(&cmd.Workspace, names.Workspace, "", "Workspace name or ID"),
		cliflags.String(&cmd.TargetURL, names.TargetURL, "", "Target URL for the browser IDE"),
		cliflags.String(&cmd.AuthSockID, names.AuthSockID, "", "Reused SSH_AUTH_SOCK id"),
		cliflags.Bool(&cmd.ForwardPorts, names.ForwardPorts, false, "Whether to forward ports"),
		cliflags.StringArray(&cmd.ExtraPorts, names.ExtraPorts, nil, "Extra ports to forward"),
		cliflags.String(&cmd.User, names.User, "", "Remote user"),
		cliflags.String(&cmd.GitSSHSigningKey, names.GitSSHSigningKey, "", "Git SSH signing key"),
		cliflags.Bool(
			&cmd.GPGAgentForwarding,
			names.SSHGPGForwarding,
			false,
			"Whether to forward the local GPG agent",
		),
		cliflags.StringArray(
			&cmd.InheritListeners,
			names.InheritListener,
			nil,
			"Inherited listener fd, format host:port=fd (repeatable, unix only)",
		),
		cliflags.Bool(
			&cmd.OpenBrowser,
			names.OpenBrowser,
			false,
			"Open a host browser pointing at --target-url once the local listener is reachable",
		),
	)
	return c
}

// parseInheritedListeners converts --inherit-listener entries into a map of
// host:port to net.Listener by wrapping the inherited file descriptors.
//
// Validate all entries before taking ownership of any inherited fd.
func parseInheritedListeners(entries []string) (map[string]net.Listener, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	specs, err := parseInheritedEntries(entries)
	if err != nil {
		return nil, err
	}
	for _, s := range specs {
		if err := requireInheritedListener(s.fd, s.label); err != nil {
			return nil, fmt.Errorf("inherited fd %d for %s: %w", s.fd, s.label.addr, err)
		}
	}
	return wrapInheritedListeners(specs, net.FileListener)
}

// inheritedEntry is one parsed --inherit-listener value.
type inheritedEntry struct {
	label listenerLabel
	fd    int
}

func parseInheritedEntries(entries []string) ([]inheritedEntry, error) {
	specs := make([]inheritedEntry, 0, len(entries))
	hosts := make(map[string]struct{}, len(entries))
	fds := make(map[int]struct{}, len(entries))
	for _, entry := range entries {
		s, err := parseInheritedListenerEntry(entry)
		if err != nil {
			return nil, err
		}
		if _, dup := hosts[s.label.addr]; dup {
			return nil, fmt.Errorf("duplicate --inherit-listener for %s", s.label.addr)
		}
		if _, dup := fds[s.fd]; dup {
			return nil, fmt.Errorf("duplicate fd %d in --inherit-listener %q", s.fd, entry)
		}
		hosts[s.label.addr] = struct{}{}
		fds[s.fd] = struct{}{}
		specs = append(specs, s)
	}
	return specs, nil
}

// closeAllListeners closes every listener in m, ignoring errors. Used on
// parseInheritedListeners error paths to avoid leaking inherited fds.
func closeAllListeners(m map[string]net.Listener) {
	for _, l := range m {
		_ = l.Close()
	}
}

func parseInheritedListenerEntry(entry string) (inheritedEntry, error) {
	hostAddr, fdText, found := strings.CutLast(entry, "=")
	if !found {
		return inheritedEntry{}, fmt.Errorf(
			"invalid --inherit-listener %q (expected host:port=fd)",
			entry,
		)
	}
	if hostAddr == "" {
		return inheritedEntry{}, fmt.Errorf(
			"invalid --inherit-listener %q (empty host:port)",
			entry,
		)
	}
	fd, err := parseInheritedFD(fdText, entry)
	if err != nil {
		return inheritedEntry{}, err
	}
	label, err := parseListenerLabel(hostAddr)
	if err != nil {
		return inheritedEntry{}, fmt.Errorf("invalid --inherit-listener %q: %w", entry, err)
	}
	return inheritedEntry{label: label, fd: fd}, nil
}

func parseInheritedFD(fdText, entry string) (int, error) {
	// 32 bits: the OS takes an int32 descriptor and would alias a larger
	// value to a lower, unrelated fd.
	n, err := strconv.ParseInt(fdText, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid fd in --inherit-listener %q: %w", entry, err)
	}
	fd := int(n)
	if strconv.Itoa(fd) != fdText {
		return 0, fmt.Errorf(
			"invalid fd in --inherit-listener %q: use plain decimal digits",
			entry,
		)
	}
	// Inherited fds from cmd.ExtraFiles start at 3; 0/1/2 are the child's
	// stdio, which net.FileListener would mishandle in confusing ways.
	if fd < 3 {
		return 0, fmt.Errorf(
			"invalid fd %d in --inherit-listener %q (must be >= 3)",
			fd,
			entry,
		)
	}
	return fd, nil
}

// wrapInheritedListeners must only see entries that passed
// requireInheritedListener: os.NewFile's finalizer closes the fd once the file
// is dropped, so wrapping an unchecked fd would close it.
//
// The originals stay open until every FileListener dup exists. A dup takes
// the lowest free fd number, so closing an original early could hand its
// number to a dup while a later entry still names it.
func wrapInheritedListeners(
	specs []inheritedEntry, fileListener func(*os.File) (net.Listener, error),
) (map[string]net.Listener, error) {
	files := make([]*os.File, len(specs))
	defer func() {
		for _, f := range files {
			if f != nil {
				_ = f.Close()
			}
		}
	}()
	for i, s := range specs {
		files[i] = os.NewFile(uintptr(s.fd), "inherited-listener-"+s.label.addr)
		if files[i] == nil {
			return nil, fmt.Errorf("invalid fd %d for %s", s.fd, s.label.addr)
		}
	}
	out := make(map[string]net.Listener, len(specs))
	for i, s := range specs {
		l, err := fileListener(files[i])
		if err != nil {
			closeAllListeners(out)
			return nil, fmt.Errorf("wrap inherited listener for %s: %w", s.label.addr, err)
		}
		out[s.label.addr] = l
	}
	return out, nil
}

// Run runs the browser-tunnel helper command.
func (cmd *BrowserTunnelCmd) Run(ctx context.Context) error {
	if cmd.Workspace == "" {
		return fmt.Errorf("workspace is required")
	}

	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return fmt.Errorf("load devsy config: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopSignals := installSignalCancel(ctx, cancel)
	defer stopSignals()

	client, err := workspace.Get(ctx, workspace.GetOptions{
		DevsyConfig: devsyConfig,
		Args:        []string{cmd.Workspace},
		Owner:       cmd.Owner,
	})
	if err != nil {
		return fmt.Errorf("get workspace: %w", err)
	}

	// Best-effort cleanup of the tunnel state file when this child exits.
	// Only remove if the PID still matches so a re-spawned tunnel's
	// state isn't accidentally clobbered.
	defer cleanupOwnedTunnelState(client.Context(), client.Workspace())

	extraListeners, err := parseInheritedListeners(cmd.InheritListeners)
	if err != nil {
		return fmt.Errorf("parse inherited listeners: %w", err)
	}

	if cmd.GPGAgentForwarding {
		if err := gpg.ForwardAgent(ctx, client); err != nil {
			return fmt.Errorf("forward gpg agent: %w", err)
		}
	}
	preparation, err := opener.NewBrowserPreparation(client.Context(), client.Workspace())
	if err != nil {
		return fmt.Errorf("identify browser preparation: %w", err)
	}
	defer preparation.Close()

	return tunnel.StartBrowserTunnel(ctx, tunnel.BrowserTunnelParams{
		DevsyConfig:        devsyConfig,
		Client:             client,
		User:               cmd.User,
		TargetURL:          cmd.TargetURL,
		ForwardPorts:       cmd.ForwardPorts,
		ExtraPorts:         cmd.ExtraPorts,
		AuthSockID:         cmd.AuthSockID,
		GitSSHSigningKey:   cmd.GitSSHSigningKey,
		GPGAgentForwarding: cmd.GPGAgentForwarding,
		ExtraListeners:     extraListeners,
		OnPrepared: func(ctx context.Context) {
			cmd.openPreparedBrowser(ctx, preparation)
		},
		// Helper lifecycle is owned by opener.KillBrowserTunnel and
		// devsy stop/delete; the EXIT_AFTER_TIMEOUT idle shutdown
		// would otherwise close the port-forward shortly after the
		// browser tab goes quiet.
		DisableIdleTimeout: true,
	})
}

func (cmd *BrowserTunnelCmd) openPreparedBrowser(
	ctx context.Context,
	preparation *opener.BrowserPreparation,
) {
	if err := preparation.Mark(); err != nil {
		pkglog.Debug("browser preparation marker unavailable")
	}
	if cmd.OpenBrowser && cmd.TargetURL != "" {
		go opener.OpenBrowserWhenReachable(ctx, cmd.TargetURL)
	}
}

// installSignalCancel registers a signal handler that cancels ctx on the
// usual termination signals. The returned func should be deferred to stop
// signal delivery.
func installSignalCancel(ctx context.Context, cancel context.CancelFunc) func() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	go func() {
		select {
		case <-signals:
			cancel()
		case <-ctx.Done():
		}
	}()
	return func() { signal.Stop(signals) }
}

// cleanupOwnedTunnelState removes the tunnel state file for the workspace
// only if it still records this process's PID, so a re-spawned tunnel's
// state isn't accidentally clobbered.
func cleanupOwnedTunnelState(contextName, workspaceID string) {
	state, rerr := opener.ReadTunnelState(contextName, workspaceID)
	if rerr != nil || state == nil || state.PID != os.Getpid() {
		return
	}
	statePath, perr := opener.TunnelStateFilePath(contextName, workspaceID)
	if perr != nil {
		return
	}
	if rmErr := os.Remove(statePath); rmErr != nil && !os.IsNotExist(rmErr) {
		pkglog.Debugf("remove tunnel state file: %v", rmErr)
	}
}
