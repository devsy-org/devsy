package gpg

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
	"k8s.io/apimachinery/pkg/util/wait"
)

var effectiveUID = os.Geteuid

type GPGConf struct {
	PublicKey  []byte
	OwnerTrust []byte
	SocketPath string
	GitKey     string
}

// IsGpgTunnelRunning reports whether a live gpg-agent forward already
// reaches the container by pinging the agent rather than scanning its
// keyring. gpg-connect-agent always exits 0 even when unreachable, so
// liveness is read from stdout: a live agent answers with a trailing "OK".
func IsGpgTunnelRunning(
	ctx context.Context,
	user string,
	client *ssh.Client,
) bool {
	var out strings.Builder
	var stderr strings.Builder
	err := runGpgTunnelProbe(user, func(command string, stdout, stderr io.Writer) error {
		return devssh.Run(ctx, devssh.RunOptions{
			Client:  client,
			Command: command,
			Stdout:  stdout,
			Stderr:  stderr,
		})
	}, &out, &stderr)
	if diagnostic := unexpectedGpgProbeDiagnostics(stderr.String()); diagnostic != "" {
		log.Debugf("gpg-agent probe stderr: %s", diagnostic)
	}
	return err == nil && strings.HasSuffix(strings.TrimSpace(out.String()), "OK")
}

func runGpgTunnelProbe(
	user string,
	run func(string, io.Writer, io.Writer) error,
	stdout io.Writer,
	stderr io.Writer,
) error {
	command := `echo "GETINFO version" | timeout 5 gpg-connect-agent --no-autostart`
	if user != "" && user != "root" {
		command = shellescape.QuoteCommand([]string{"su", "-c", command, user})
	}

	return run(command, stdout, stderr)
}

func unexpectedGpgProbeDiagnostics(stderr string) string {
	var diagnostics []string
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && line != "gpg-connect-agent: no gpg-agent running in this session" {
			diagnostics = append(diagnostics, line)
		}
	}
	return strings.Join(diagnostics, "\n")
}

func GetHostPubKey() ([]byte, error) {
	return exec.Command("gpg", "--armor", "--export").Output()
}

func GetHostOwnerTrust() ([]byte, error) {
	return exec.Command("gpg", "--export-ownertrust").Output()
}

func StopGpgAgent() error {
	return exec.Command("gpgconf", "--kill", "gpg-agent").Run()
}

func (g *GPGConf) ImportGpgKey() error {
	return runGpgWithStdin(g.PublicKey, "--import")
}

func (g *GPGConf) ImportOwnerTrust() error {
	return runGpgWithStdin(g.OwnerTrust, "--import-ownertrust")
}

func runGpgWithStdin(input []byte, args ...string) error {
	//nolint:gosec // args are internal gpg directive literals
	cmd := exec.Command("gpg", args...)
	return runGpgImport(cmd, input)
}

func runGpgImport(cmd *exec.Cmd, input []byte) error {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	go func() {
		defer func() { _ = stdin.Close() }()
		_, _ = stdin.Write(input)
	}()

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("gpg %s: %s: %w",
			strings.Join(cmd.Args[1:], " "), diagnosticredact.EnvironmentRecord(string(out)), err)
	}
	return nil
}

var gpgConfDirectives = []string{"use-agent", "no-autostart"}

func SetupGpgConf() error {
	existing, err := os.ReadFile(gpgConfigPath())
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	f, err := os.OpenFile(gpgConfigPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	return appendMissingDirectives(f, string(existing))
}

func appendMissingDirectives(f *os.File, existing string) error {
	needsLeadingNewline := existing != "" && !strings.HasSuffix(existing, "\n")

	for _, directive := range gpgConfDirectives {
		if containsDirective(existing, directive) {
			continue
		}
		line := directive + "\n"
		if needsLeadingNewline {
			line = "\n" + line
			needsLeadingNewline = false
		}
		if _, err := f.WriteString(line); err != nil {
			return err
		}
	}

	return nil
}

func containsDirective(config, directive string) bool {
	for line := range strings.SplitSeq(config, "\n") {
		if strings.TrimSpace(line) == directive {
			return true
		}
	}
	return false
}

// ContainerSocketPath is the container-local path the host gpg-agent socket is
// forwarded to; any workspace user can reach it.
const ContainerSocketPath = "/tmp/S.gpg-agent"

func (g *GPGConf) SetupRemoteSocketDirTree() error {
	runUserDir := filepath.Join("/run/user", strconv.Itoa(os.Getuid()))

	if err := privilegedCommand("mkdir", "-p", runUserDir).Run(); err != nil {
		return err
	}

	return privilegedCommand("chown", "-R",
		strconv.Itoa(os.Getuid())+":"+strconv.Itoa(os.Getgid()),
		runUserDir,
	).Run()
}

func (g *GPGConf) SetupRemoteSocketLink(ctx context.Context) error {
	links := []string{
		filepath.Join(os.Getenv("HOME"), ".gnupg", "S.gpg-agent"),
		filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "gnupg", "S.gpg-agent"),
	}

	for _, link := range links {
		//nolint:gosec // link derives from $HOME and the current uid, not user input
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			return err
		}
		//nolint:gosec // path is inside the GPG forwarding directory
		_ = os.Remove(link)
		if err := os.Symlink(g.SocketPath, link); err != nil {
			return err
		}
	}

	return g.claimForwardedSocket(ctx)
}

// claimForwardedSocket takes ownership of the socket, which the ssh server
// binds as root; a non-root user needs write access to connect. The socket
// is bound asynchronously by the ssh server, so this waits for it to appear.
func (g *GPGConf) claimForwardedSocket(ctx context.Context) error {
	if err := g.waitForForwardedSocket(ctx); err != nil {
		return err
	}

	owner := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())

	return privilegedCommand("chown", owner, g.SocketPath).Run()
}

func privilegedCommand(name string, args ...string) *exec.Cmd {
	if effectiveUID() != 0 {
		args = append([]string{name}, args...)
		name = "sudo"
	}
	//nolint:gosec,noctx // short workspace setup commands with internally selected executables
	return exec.Command(name, args...)
}

func (g *GPGConf) waitForForwardedSocket(ctx context.Context) error {
	backoff := wait.Backoff{
		Duration: 200 * time.Millisecond,
		Factor:   1.5,
		Jitter:   0.1,
		Steps:    15,
		Cap:      2 * time.Second,
	}

	err := wait.ExponentialBackoffWithContext(ctx, backoff, func(_ context.Context) (bool, error) {
		info, err := os.Stat(g.SocketPath)
		if err != nil {
			if os.IsNotExist(err) {
				return false, nil // Retry
			}
			return false, fmt.Errorf("inspect forwarded gpg socket %q: %w", g.SocketPath, err)
		}
		if info.Mode()&os.ModeSocket == 0 {
			return false, fmt.Errorf("path %q exists but is not a unix socket", g.SocketPath)
		}
		return true, nil
	})
	if wait.Interrupted(err) {
		return fmt.Errorf(
			"forwarded gpg socket %q did not appear as expected: %w",
			g.SocketPath,
			err,
		)
	}
	if err != nil {
		return err
	}

	return nil
}

func gpgConfigPath() string {
	return filepath.Join(os.Getenv("HOME"), ".gnupg", "gpg.conf")
}
