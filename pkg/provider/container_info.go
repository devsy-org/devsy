package provider

import (
	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/types"
)

type ContainerWorkspaceInfo struct {
	IDE                     WorkspaceIDEConfig        `json:"ide"`
	CLIOptions              ContainerOptions          `json:"cliOptions"`
	Dockerless              ProviderDockerlessOptions `json:"dockerless"`
	ContainerTimeout        string                    `json:"containerInactivityTimeout,omitempty"`
	StopOnIdle              bool                      `json:"stopOnIdle,omitempty"`
	LifecycleOwner          ContainerLifecycleOwner   `json:"lifecycleOwner,omitempty"`
	Source                  ContainerSource           `json:"source"`
	PullFromInsideContainer types.StrBool             `json:"pullFromInsideContainer,omitempty"`
	Agent                   ContainerAgentConfig      `json:"agent"`
	SetupRun                *SetupRunRef              `json:"setupRun,omitempty"`
}

type ContainerOptions struct {
	LifecycleTerminal       *LifecycleTerminalRequest `json:"lifecycleTerminal,omitempty"`
	WorkspaceEnv            []string                  `json:"workspaceEnv,omitempty"`
	TerminalSecretEnvNames  []string                  `json:"terminalSecretEnvNames,omitempty"`
	SkipPostCreate          bool                      `json:"skipPostCreate,omitempty"`
	SkipPostStart           bool                      `json:"skipPostStart,omitempty"`
	SkipPostAttach          bool                      `json:"skipPostAttach,omitempty"`
	SkipNonBlockingCommands bool                      `json:"skipNonBlockingCommands,omitempty"`
	WaitFor                 string                    `json:"waitFor,omitempty"`
	Recreate                bool                      `json:"recreate,omitempty"`
	Reset                   bool                      `json:"reset,omitempty"`
	DisableDaemon           bool                      `json:"disableDaemon,omitempty"`

	GitCloneStrategy            git.CloneStrategy `json:"gitCloneStrategy,omitempty"`
	GitCloneRecursiveSubmodules bool              `json:"gitCloneRecursive,omitempty"`
	GitLFSMode                  git.LFSMode       `json:"gitLFSMode,omitempty"`
	StrictHostKeyChecking       bool              `json:"strictHostKeyChecking,omitempty"`
}

type ContainerSource struct {
	GitRepository  string `json:"gitRepository,omitempty"`
	GitBranch      string `json:"gitBranch,omitempty"`
	GitCommit      string `json:"gitCommit,omitempty"`
	GitPRReference string `json:"gitPRReference,omitempty"`
	GitSubPath     string `json:"gitSubDir,omitempty"`
	Snapshot       string `json:"snapshot,omitempty"`
}

func NewContainerOptions(o CLIOptions) ContainerOptions {
	return ContainerOptions{
		LifecycleTerminal:           o.LifecycleTerminal,
		WorkspaceEnv:                o.WorkspaceEnv,
		TerminalSecretEnvNames:      o.TerminalSecretEnvNames,
		SkipPostCreate:              o.SkipPostCreate,
		SkipPostStart:               o.SkipPostStart,
		SkipPostAttach:              o.SkipPostAttach,
		SkipNonBlockingCommands:     o.SkipNonBlockingCommands,
		WaitFor:                     o.WaitFor,
		Recreate:                    o.Recreate,
		Reset:                       o.Reset,
		DisableDaemon:               o.DisableDaemon,
		GitCloneStrategy:            o.GitCloneStrategy,
		GitCloneRecursiveSubmodules: o.GitCloneRecursiveSubmodules,
		GitLFSMode:                  o.GitLFSMode,
		StrictHostKeyChecking:       o.StrictHostKeyChecking,
	}
}

func NewContainerSource(s WorkspaceSource) ContainerSource {
	return ContainerSource{
		GitRepository:  s.GitRepository,
		GitBranch:      s.GitBranch,
		GitCommit:      s.GitCommit,
		GitPRReference: s.GitPRReference,
		GitSubPath:     s.GitSubPath,
		Snapshot:       s.Snapshot,
	}
}

func (s ContainerSource) WorkspaceSource() WorkspaceSource {
	return WorkspaceSource{
		GitRepository:  s.GitRepository,
		GitBranch:      s.GitBranch,
		GitCommit:      s.GitCommit,
		GitPRReference: s.GitPRReference,
		GitSubPath:     s.GitSubPath,
		Snapshot:       s.Snapshot,
	}
}

func (o ContainerOptions) GitCheckout() GitCheckoutOptions {
	return GitCheckoutOptions{
		CloneStrategy:         o.GitCloneStrategy,
		LFSMode:               o.GitLFSMode,
		RecursiveSubmodules:   o.GitCloneRecursiveSubmodules,
		StrictHostKeyChecking: o.StrictHostKeyChecking,
	}
}
