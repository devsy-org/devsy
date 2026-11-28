package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"

	"github.com/devsy-org/devsy/pkg/pool/egress/sidecar"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	configName = "egress.json"
	configMode = 0o600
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
	addr    netip.Addr
	session subnet
	other   []subnet
	bridge  subnet
}

func (p *Provider) writeEgressConfig(spec provider.Spec, plan egressConfigPlan) error {
	if err := checkPool(context.Background(), spec.Pool); err != nil {
		return err
	}
	if !session.OwnsID(spec.Pool, spec.Session) {
		return provider.ErrInvalidSession
	}
	s := scope{pool: spec.Pool, session: spec.Session}
	path := p.configPath(s)
	if !validBindPath(path) {
		return errors.New("egress config needs a clean absolute bind path")
	}
	cfg := spec.Egress.Config
	cfg.Version = sidecar.ConfigVersion
	cfg.SessionID = spec.Session
	cfg.Bind = bindAddress(plan.addr)
	cfg.EventsSocket = socketTarget
	cfg.AlwaysDeny = alwaysDeny(append(slices.Clone(plan.other), plan.session), plan.bridge)
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if _, err := sidecar.Parse(data); err != nil {
		return err
	}
	for _, dir := range p.configDirs(s) {
		if err := ensurePrivateDir(dir); err != nil {
			return fmt.Errorf("prepare egress config directory: %w", err)
		}
	}
	return writePrivateConfig(path, data)
}

func writePrivateConfig(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".egress-*")
	if err != nil {
		return fmt.Errorf("create egress config: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := writeConfigFile(tmp, data); err != nil {
		return fmt.Errorf("write egress config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("publish egress config: %w", err)
	}
	return nil
}

func writeConfigFile(file *os.File, data []byte) error {
	_, err := file.Write(data)
	if err == nil {
		err = file.Chmod(configMode)
	}
	return errors.Join(err, file.Close())
}

func (p *Provider) removeEgressConfig(s scope) error {
	for _, dir := range p.configDirs(s) {
		if err := checkPrivateDir(dir); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return fmt.Errorf("locate egress config: %w", err)
		}
	}
	if err := os.Remove(p.configPath(s)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove egress config: %w", err)
	}
	return nil
}
