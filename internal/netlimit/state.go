package netlimit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/atomicfile"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

const stateFile = "limit.json"

type State struct {
	UID     string                 `json:"uid"`
	Docker  string                 `json:"docker,omitempty"`
	Allow   []poolconfig.AllowRule `json:"allow,omitempty"`
	Keys    []Key                  `json:"keys,omitempty"`
	Open    []string               `json:"openNetworks,omitempty"`
	Compose *composeState          `json:"compose,omitempty"`
	// Sandbox marks a microVM limit, whose proxy is a process on this computer.
	Sandbox bool `json:"sandbox,omitempty"`
	// Remote marks a limit on the machine the workspace is on, not this computer.
	Remote bool `json:"remote,omitempty"`
}

func (s *State) ComposeProject() string {
	if s.Compose == nil {
		return ""
	}
	return s.Compose.Project
}

func (s *State) Environment() map[string]string {
	if s.Sandbox {
		return LocalEnvironment(s.Keys, SandboxPort)
	}
	env := Environment(s.Keys)
	if s.Compose != nil && len(s.Compose.Direct) != 0 {
		direct := env["NO_PROXY"] + "," + strings.Join(s.Compose.Direct, ",")
		env["NO_PROXY"], env["no_proxy"] = direct, direct
	}
	return env
}

func statePath(context, workspaceID string) (string, error) {
	dir, err := provider.GetWorkspaceDir(context, workspaceID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, stateFile), nil
}

func Load(context, workspaceID string) (*State, error) {
	path, err := statePath(context, workspaceID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil //nolint:nilnil // no state means the workspace has no limit
	}
	if err != nil {
		return nil, fmt.Errorf("read workspace limits: %w", err)
	}
	state := &State{}
	if err := json.Unmarshal(data, state); err != nil {
		return nil, fmt.Errorf("read workspace limits from %s: %w", path, err)
	}
	return state, nil
}

func (s *State) Save(context, workspaceID string) error {
	path, err := statePath(context, workspaceID)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	err = atomicfile.Write(path, data, 0o600)
	if syncErr, ok := errors.AsType[*atomicfile.PostCommitError](err); ok {
		log.Warnf("workspace limits were saved but could not be synced: %v", syncErr)
		return nil
	}
	return err
}

func Forget(context, workspaceID string) error {
	path, err := statePath(context, workspaceID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *State) Covers(variable string) bool {
	return slices.ContainsFunc(s.Keys, func(k Key) bool {
		return slices.Contains(presets[k.Provider].keyNames, variable) ||
			presets[k.Provider].baseURL == variable
	})
}
