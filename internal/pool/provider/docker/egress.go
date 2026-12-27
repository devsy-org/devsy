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

	"github.com/devsy-org/devsy/internal/pool/provider"
)

const (
	// sidecarBinary is the executable pinned in the sidecar image.
	sidecarBinary    = "/devsy"
	enforcedLabel    = provider.LabelEgress
	egressEnabled    = "true"
	noPrivileges     = "no-new-privileges"
	socketTarget     = "/events.sock"
	configTarget     = "/egress.json"
	routesTarget     = "/routes.json"
	flagEnv          = "--env"
	flagSecurityOpt  = "--security-opt"
	sidecarRoleLabel = provider.LabelRole + "=" + provider.RoleSidecar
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

func (p *Provider) validateEgressSpec(spec provider.Spec) error {
	if err := p.validateEgressSpecPath(spec); err != nil {
		return err
	}
	return p.validateEventsSocket(
		scope{pool: spec.Pool, session: spec.Session},
		spec.Egress.EventsSocket,
	)
}

func (p *Provider) validateEgressSpecPath(spec provider.Spec) error {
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
	return nil
}

func (p *Provider) validateEventsSocket(s scope, socket string) error {
	uid, _ := p.egressIdentity()
	if uid < 0 {
		return provider.ErrEgressUnsupported
	}
	if err := applyPrivateDirs(p.eventDirs(s), checkPrivateDir); err != nil {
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
	_, err := LocalEndpoint(ctx, p.docker)
	return err
}

// LocalEndpoint resolves the selected Docker endpoint and requires a local
// Unix socket. A local endpoint alone does not establish where the daemon runs.
func LocalEndpoint(ctx context.Context, runner Runner) (string, error) {
	errRemote := errors.New("egress requires a local Docker daemon with a Unix socket")
	if host := os.Getenv("DOCKER_HOST"); host != "" {
		if !localHost(host) {
			return "", errRemote
		}
		if os.Getenv("DOCKER_CONTEXT") == "" {
			return host, nil
		}
	}
	raw, err := runner.Run(ctx, "context", "inspect",
		"--format", `{{(index .Endpoints "docker").Host}}`)
	if err != nil {
		return "", fmt.Errorf("inspect Docker context for egress: %w", err)
	}
	endpoint := strings.TrimSpace(string(raw))
	if !localHost(endpoint) {
		return "", errRemote
	}
	return endpoint, nil
}

func localHost(host string) bool {
	path, ok := strings.CutPrefix(host, "unix://")
	return ok && strings.HasPrefix(path, "/")
}

func (p *Provider) sidecarCreateArgs(
	spec provider.Spec, networkID, root string,
) ([]string, error) {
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
	args = append(args, labelArgs(spec, root)...)
	config := p.configPath(scope{pool: spec.Pool, session: spec.Session})
	args = append(args,
		"--label", sidecarRoleLabel, "--label", enforcedLabel+"="+egressEnabled,
		"--label", workspaceImage+"="+spec.Image,
		"--network", networkID, "--network-alias", provider.SidecarHost,
		"--read-only", "--cap-drop", "ALL", flagSecurityOpt, noPrivileges,
		"--ipc", "private", "--privileged=false", "--user", user,
		flagPidsLimit, "64", flagMemory, "64m", flagCPUs, "0.5",
		"--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=4m",
		flagEnv, "DEVSY_DISABLE_TELEMETRY=true", flagEnv, "HOME=/tmp",
		"--restart", "no", flagPullNever,
		"--mount", bindMount(config, configTarget),
		"--mount", bindMount(spec.Egress.EventsSocket, socketTarget))
	if len(spec.Egress.Routes) != 0 {
		routes := p.routesPath(scope{pool: spec.Pool, session: spec.Session})
		args = append(args, "--mount", bindMount(routes, routesTarget))
	}
	for _, key := range sidecarProxyVars {
		args = append(args, flagEnv, key, flagEnv, strings.ToLower(key))
	}
	return append(args, "--entrypoint", sidecarBinary, "--", spec.Egress.Image,
		"internal", "egress-proxy", "--config", configTarget), nil
}

var sidecarProxyVars = provider.WorkspaceProxyNames()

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
	spec provider.Spec, network workspaceNetwork, root string, imageEnv []string,
) ([]string, error) {
	return egressContainerCreateArgs(spec, network, root,
		egressProcess{role: provider.RoleWorkspace, imageEnv: imageEnv})
}

type egressProcess struct {
	role     string
	argv     []string
	imageEnv []string
}

func egressContainerCreateArgs(
	spec provider.Spec, network workspaceNetwork, root string, process egressProcess,
) ([]string, error) {
	if !validID(network.id) {
		return nil, errors.New("egress requires a full Docker network ID")
	}
	args := roleCreateFlags(spec, network.id, root, process.role)
	args = append(args, flagLabel, enforcedLabel+"=true",
		"--cap-drop", "NET_RAW", flagSecurityOpt, noPrivileges, "--cgroupns", "private")
	for _, env := range workspaceImageProxyEnv(network.addr, process.imageEnv) {
		args = append(args, flagEnv, env)
	}
	argv := process.argv
	if len(argv) > 0 {
		args = append(args, "--entrypoint", argv[0], "--no-healthcheck")
		argv = argv[1:]
	}
	if process.role == provider.RoleWorkspace {
		args = appendWorkspaceLimits(args, spec.Limits)
	}
	return append(append(args, "--", spec.Image), argv...), nil
}

func workspaceProxyEnv(addr netip.Addr) []string {
	var env []string
	for _, name := range provider.WorkspaceProxyNames() {
		suffix := proxyEnvValue(name, addr)
		env = append(env, name+suffix, strings.ToLower(name)+suffix)
	}
	return env
}

func proxyEnvValue(name string, addr netip.Addr) string {
	switch name {
	case provider.HTTPProxy, provider.HTTPSProxy:
		return "=http://" + bindAddress(addr)
	case provider.NoProxy:
		return "=127.0.0.1,localhost,::1," + provider.SidecarHost
	default:
		return ""
	}
}

// workspaceImageProxyEnv adds overrides by exact spelling because Docker merges env case-sensitively.
func workspaceImageProxyEnv(addr netip.Addr, imageEnv []string) []string {
	env := workspaceProxyEnv(addr)
	return append(env, proxyVariantOverrides(env, imageEnv)...)
}

func proxyVariantOverrides(canonical, imageEnv []string) []string {
	var overrides []string
	seen := make(map[string]bool)
	for _, entry := range imageEnv {
		key, _, _ := strings.Cut(entry, "=")
		if seen[key] {
			continue
		}
		seen[key] = true
		if override, ok := proxyVariantOverride(canonical, key); ok {
			overrides = append(overrides, override)
		}
	}
	return overrides
}

func proxyVariantOverride(canonical []string, key string) (string, bool) {
	for _, env := range canonical {
		name, value, assigned := strings.Cut(env, "=")
		if !strings.EqualFold(key, name) {
			continue
		}
		if key == name || key == strings.ToLower(name) || key == strings.ToUpper(name) {
			return "", false
		}
		if !assigned {
			return key, true
		}
		return key + "=" + value, true
	}
	return "", false
}
