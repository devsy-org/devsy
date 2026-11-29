package docker

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	// sidecarBinary is the executable the sidecar image must supply on PATH.
	sidecarBinary    = "devsy"
	enforcedLabel    = "devsy.sh/pool-egress"
	noPrivileges     = "no-new-privileges"
	socketTarget     = "/events.sock"
	configTarget     = "/egress.json"
	flagEnv          = "--env"
	flagSecurityOpt  = "--security-opt"
	sidecarRoleLabel = provider.LabelRole + "=" + provider.RoleSidecar
	envAllProxy      = "ALL_PROXY"
	envAllProxyLower = "all_proxy"
	socketName       = "events.sock"
	workspaceImage   = "devsy.sh/pool-workspace-image"
)

// ErrEgressRootUnsupported reports that the pool must not run as root to enforce egress.
var ErrEgressRootUnsupported = errors.New("the pool must not run as root to enforce egress")

func processEgressIdentity() (uid, gid int) { return os.Geteuid(), os.Getegid() }

func unsupportedEgress(err error) error {
	if errors.Is(err, provider.ErrEgressUnsupported) {
		return err
	}
	return errors.Join(provider.ErrEgressUnsupported, err)
}

func (p *Provider) refuseEgress(spec provider.Spec) error {
	if _, err := p.sidecarUser(); err != nil {
		if errors.Is(err, provider.ErrEgressUnsupported) {
			return err
		}
		return errors.Join(provider.ErrEgressUnsupported, err)
	}
	return errors.Join(provider.ErrEgressUnsupported, p.validateEgressSpec(spec))
}

// EventsSocketPath returns the path where the pool must listen before Spawn.
func (p *Provider) EventsSocketPath(pool, id string) (string, error) {
	if err := checkPool(context.Background(), pool); err != nil {
		return "", err
	}
	if !session.OwnsID(pool, id) {
		return "", provider.ErrInvalidSession
	}
	s := scope{pool: pool, session: id}
	path := filepath.Join(filepath.Dir(p.configPath(s)), socketName)
	if !validBindPath(path) {
		return "", errors.New("egress event socket needs a clean absolute bind path")
	}
	return path, nil
}

func (p *Provider) validateEgressSpec(spec provider.Spec) error {
	if spec.Egress == nil {
		return errors.New("egress spec is required")
	}
	if err := provider.CheckImage(spec.Egress.Image); err != nil {
		return err
	}
	if err := spec.Egress.Config.ValidateRulesAndLimits(); err != nil {
		return err
	}
	state := p.configPath(scope{pool: spec.Pool, session: spec.Session})
	socket := spec.Egress.EventsSocket
	if !validBindPath(state) || !validBindPath(socket) {
		return errors.New("egress config and event socket need clean absolute bind paths")
	}
	want, err := p.EventsSocketPath(spec.Pool, spec.Session)
	if err != nil {
		return err
	}
	if socket != want {
		return errors.New("egress event socket must be at the provider session path")
	}
	return p.validateEventsSocket(scope{pool: spec.Pool, session: spec.Session}, socket)
}

func (p *Provider) validateEventsSocket(s scope, socket string) error {
	uid, _ := p.egressIdentity()
	if uid < 0 {
		return provider.ErrEgressUnsupported
	}
	if err := p.checkConfigDirs(s); err != nil {
		return fmt.Errorf("egress event socket parent: %w", err)
	}
	info, err := os.Lstat(socket)
	if err != nil {
		return fmt.Errorf("stat egress event socket: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New("egress event path is not a Unix socket")
	}
	if !ownedByUID(info, uid) {
		return errors.New("egress event socket must be owned by the current user")
	}
	if runtime.GOOS != goosWindows && info.Mode().Perm() != configMode {
		return errors.New("egress event socket must have mode 0600")
	}
	return nil
}

func validBindPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path &&
		!strings.ContainsAny(path, ",\"\r\n")
}

func (p *Provider) checkLocalDaemon(ctx context.Context) error {
	errRemote := errors.New("egress requires a local Docker daemon with a Unix socket")
	if host := os.Getenv("DOCKER_HOST"); host != "" {
		if !localHost(host) {
			return errRemote
		}
		if os.Getenv("DOCKER_CONTEXT") == "" {
			return nil
		}
	}
	raw, err := p.docker.Run(ctx, "context", "inspect",
		"--format", `{{(index .Endpoints "docker").Host}}`)
	if err != nil {
		return fmt.Errorf("inspect Docker context for egress: %w", err)
	}
	if !localHost(strings.TrimSpace(string(raw))) {
		return errRemote
	}
	return nil
}

func localHost(host string) bool {
	path, ok := strings.CutPrefix(host, "unix://")
	return ok && strings.HasPrefix(path, "/")
}

func (p *Provider) sidecarCreateArgs(spec provider.Spec, networkID string) ([]string, error) {
	user, err := p.sidecarUser()
	if err != nil {
		return nil, err
	}
	if !validID(networkID) {
		return nil, errors.New("egress requires a full Docker network ID")
	}
	if err := p.validateEgressSpec(spec); err != nil {
		return nil, err
	}
	args := []string{
		nounContainer,
		verbCreate,
		"--name",
		resourcePrefix + spec.Session + "-sidecar",
	}
	args = append(args, labelArgs(spec)...)
	config := p.configPath(scope{pool: spec.Pool, session: spec.Session})
	args = append(args,
		"--label", sidecarRoleLabel, "--label", workspaceImage+"="+spec.Image,
		"--network", networkID, "--network-alias", "egress",
		"--read-only", "--cap-drop", "ALL", flagSecurityOpt, noPrivileges,
		"--ipc", "private", "--privileged=false", "--user", user,
		"--pids-limit", "64", "--memory", "64m", "--cpus", "0.5",
		"--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=4m",
		flagEnv, "DEVSY_DISABLE_TELEMETRY=true", flagEnv, "HOME=/tmp",
		"--restart", "no", flagPullNever,
		"--mount", bindMount(config, configTarget),
		"--mount", bindMount(spec.Egress.EventsSocket, socketTarget))
	for _, key := range sidecarProxyVars {
		args = append(args, flagEnv, key, flagEnv, strings.ToLower(key))
	}
	return append(args, "--entrypoint", sidecarBinary, "--", spec.Egress.Image,
		"internal", "egress-proxy", "--config", configTarget), nil
}

var sidecarProxyVars = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", envAllProxy, "FTP_PROXY"}

func (p *Provider) sidecarUser() (string, error) {
	uid, gid := p.egressIdentity()
	switch {
	case uid < 0: // Windows has no Unix uid.
		return "", provider.ErrEgressUnsupported
	case uid == 0:
		return "", ErrEgressRootUnsupported
	default:
		return fmt.Sprintf("%d:%d", uid, max(1, gid)), nil
	}
}

func bindMount(source, target string) string {
	return "type=bind,source=" + source + ",target=" + target + ",readonly"
}

func egressWorkspaceCreateArgs(
	spec provider.Spec,
	networkID string,
	addr netip.Addr,
) ([]string, error) {
	if !validID(networkID) {
		return nil, errors.New("egress requires a full Docker network ID")
	}
	args := workspaceCreateFlags(spec, networkID)
	proxy := "http://" + bindAddress(addr)
	return append(args,
		"--label", enforcedLabel+"=true",
		"--cap-drop", "NET_RAW", flagSecurityOpt, noPrivileges,
		flagEnv, "HTTP_PROXY="+proxy, flagEnv, "HTTPS_PROXY="+proxy,
		flagEnv, "http_proxy="+proxy, flagEnv, "https_proxy="+proxy,
		flagEnv, "NO_PROXY=127.0.0.1,localhost,::1", flagEnv, "no_proxy=127.0.0.1,localhost,::1",
		flagEnv, envAllProxy, flagEnv, envAllProxyLower,
		flagEnv, "FTP_PROXY", flagEnv, "ftp_proxy", "--", spec.Image,
	), nil
}
