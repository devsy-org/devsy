package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/pkg/pool/egress/sidecar"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	configName       = "egress.json"
	configMode       = 0o600
	configTempPrefix = ".egress-"
)

func defaultStateDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return defaultLockDir() + "-state"
	}
	return filepath.Join(base, "devsy-pool-state")
}

func (p *Provider) configDirs(s scope) []string {
	pool := filepath.Join(p.stateDir, "pool-"+s.pool)
	return []string{p.stateDir, pool, filepath.Join(pool, s.session)}
}

func (p *Provider) configPath(s scope) string {
	dirs := p.configDirs(s)
	return filepath.Join(dirs[len(dirs)-1], configName)
}

type egressConfigPlan struct {
	session subnet
	other   []subnet
	bridge  subnet
}

func (p *Provider) writeEgressConfig(spec provider.Spec, plan egressConfigPlan) error {
	if _, err := p.sidecarUser(); err != nil {
		return unsupportedEgress(err)
	}
	if err := checkPool(context.Background(), spec.Pool); err != nil {
		return err
	}
	if !session.OwnsID(spec.Pool, spec.Session) {
		return provider.ErrInvalidSession
	}
	s := scope{pool: spec.Pool, session: spec.Session}
	return p.persistEgressConfig(s, plan.config(spec), plan)
}

func (plan egressConfigPlan) config(spec provider.Spec) sidecar.Config {
	cfg := spec.Egress.Config
	cfg.Version = sidecar.ConfigVersion
	cfg.SessionID = spec.Session
	cfg.BindNetwork = plan.session.prefix.String()
	cfg.BindPort = proxyPort
	cfg.EventsSocket = socketTarget
	cfg.AlwaysDeny = alwaysDeny(append(slices.Clone(plan.other), plan.session), plan.bridge)
	return cfg
}

func (p *Provider) persistEgressConfig(s scope, cfg sidecar.Config, plan egressConfigPlan) error {
	path := p.configPath(s)
	if !validBindPath(path) {
		return errors.New("egress config needs a clean absolute bind path")
	}
	if err := plan.validateBind(cfg); err != nil {
		return err
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if _, err := sidecar.Parse(data); err != nil {
		return err
	}
	if err := p.ensureConfigDirs(s); err != nil {
		return err
	}
	return writePrivateConfig(path, data)
}

var egressLinkLocal = netip.MustParsePrefix("169.254.0.0/16")

func (plan egressConfigPlan) validateBind(cfg sidecar.Config) error {
	bind, err := netip.ParsePrefix(cfg.BindNetwork)
	switch {
	case err != nil || !bind.Addr().Is4() || bind != bind.Masked() || bind != plan.session.prefix:
		return errors.New("bindNetwork must be the canonical IPv4 subnet of the session network")
	case bind.Overlaps(plan.bridge.prefix):
		return errors.New("bindNetwork overlaps the outbound bridge")
	case bind.Overlaps(egressLinkLocal):
		return errors.New("bindNetwork overlaps the IPv4 link-local range")
	}
	if err := validateBindPort(cfg.BindPort); err != nil {
		return err
	}
	return plan.validateDeny(bind, cfg.AlwaysDeny)
}

func validateBindPort(port int) error {
	switch {
	case port < 1 || port > 65535:
		return errors.New("bindPort is outside 1..65535")
	case port != proxyPort:
		return errors.New("bindPort must match the workspace proxy port")
	}
	return nil
}

func (plan egressConfigPlan) validateDeny(bind netip.Prefix, deny []string) error {
	// Deduplication must not turn a conflicting range from another network into an own entry.
	own := []string{bind.String()}
	if plan.session.gateway.IsValid() {
		own = append(own, netip.PrefixFrom(plan.session.gateway, 32).String())
	}
	missing := slices.ContainsFunc(
		own,
		func(entry string) bool { return !slices.Contains(deny, entry) },
	)
	if missing {
		return errors.New("alwaysDeny must include the session subnet and gateway, if present")
	}
	other := alwaysDeny(plan.other, plan.bridge)
	for _, entry := range deny {
		if slices.Contains(own, entry) && !slices.Contains(other, entry) {
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return fmt.Errorf("alwaysDeny entry %q is not a CIDR", entry)
		}
		if bind.Overlaps(prefix) {
			return fmt.Errorf("bindNetwork overlaps alwaysDeny entry %s", prefix)
		}
	}
	return nil
}

func (p *Provider) checkConfigDirs(s scope) error {
	for _, dir := range p.configDirs(s) {
		if err := checkPrivateDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) ensureConfigDirs(s scope) error {
	for _, dir := range p.configDirs(s) {
		if err := ensurePrivateDir(dir); err != nil {
			return fmt.Errorf("prepare egress config directory: %w", err)
		}
	}
	return nil
}

func ensurePrivateDir(dir string) error {
	if err := os.Mkdir(dir, bridgeDirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return checkPrivateDir(dir)
}

func checkPrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || (runtime.GOOS != goosWindows && info.Mode().Perm() != bridgeDirMode) {
		return errors.New("directory must be a private directory with mode 0700")
	}
	if !callerOwns(info) {
		return errors.New("directory must be owned by the current user")
	}
	return refuseForeignLinks(dir)
}

func writePrivateConfig(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), configTempPrefix+"*")
	if err != nil {
		return fmt.Errorf("create egress config: %w", err)
	}
	return publishPrivateConfig(tmp, path, data, (*os.File).Sync)
}

func publishPrivateConfig(tmp *os.File, path string, data []byte, sync func(*os.File) error) error {
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := writeConfigFile(tmp, data, sync); err != nil {
		return fmt.Errorf("write egress config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("publish egress config: %w", err)
	}
	syncConfigDir(filepath.Dir(path))
	return nil
}

func writeConfigFile(file *os.File, data []byte, sync func(*os.File) error) error {
	_, err := file.Write(data)
	if err == nil {
		err = file.Chmod(configMode)
	}
	if err == nil {
		err = sync(file)
	}
	return errors.Join(err, file.Close())
}

func syncConfigDir(path string) {
	if runtime.GOOS == goosWindows {
		return
	}
	dir, err := os.Open(filepath.Clean(path))
	if err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
}

func (p *Provider) removeEgressState(s scope, enforced bool, clean func(string) error) error {
	dirs := p.configDirs(s)
	existing := dirs[:0]
	for _, dir := range dirs {
		if err := checkPrivateDir(dir); errors.Is(err, os.ErrNotExist) {
			return pruneConfigDirs(existing)
		} else if err != nil {
			if !enforced {
				return nil
			}
			return fmt.Errorf("locate egress config: %w", err)
		}
		existing = append(existing, dir)
	}
	if err := clean(dirs[len(dirs)-1]); err != nil {
		return err
	}
	return pruneConfigDirs(dirs)
}

func removeConfigFile(dir string) error {
	path := filepath.Join(dir, configName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("locate egress config: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("egress config is not a regular file")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove egress config: %w", err)
	}
	return nil
}

func removeSessionEgressFiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list egress session directory: %w", err)
	}
	for _, entry := range entries {
		if err := checkSessionEgressFile(dir, entry.Name()); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove egress session file: %w", err)
		}
	}
	return nil
}

func checkSessionEgressFile(dir, name string) error {
	info, err := os.Lstat(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("locate egress session file: %w", err)
	}
	return checkSessionEgressType(name, info.Mode())
}

func checkSessionEgressType(name string, mode os.FileMode) error {
	switch {
	case name == socketName:
		if mode.Type() != os.ModeSocket {
			return errors.New("egress event path is not a Unix socket")
		}
	case name == configName || strings.HasPrefix(name, configTempPrefix):
		if !mode.IsRegular() {
			return errors.New("egress config is not a regular file")
		}
	default:
		return fmt.Errorf("unexpected file in egress session directory: %q", name)
	}
	return nil
}

func pruneConfigDirs(dirs []string) error {
	for i := len(dirs) - 1; i > 0; i-- {
		if err := removeEmptyConfigDir(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}

func removeEmptyConfigDir(path string) error {
	err := syscall.Rmdir(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrExist) &&
		!errors.Is(err, syscall.ENOTEMPTY) {
		return fmt.Errorf("remove egress config directory: %w", err)
	}
	return nil
}
