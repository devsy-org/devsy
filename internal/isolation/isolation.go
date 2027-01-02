package isolation

import (
	"fmt"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/provider"
)

const (
	Strong    = "strong"
	MicroVM   = "microvm"
	dockerSbx = "docker-sandbox"
)

var officialRepositories = map[string]string{
	"devsy-org/devsy-provider-microsandbox":   provider.MicrosandboxDriver,
	"devsy-org/devsy-provider-docker-sandbox": dockerSbx,
}

var preference = []string{provider.MicrosandboxDriver, dockerSbx, provider.AppleDriver}

func Validate(level string) error {
	if level != "" && level != Strong {
		return fmt.Errorf("invalid isolation %q: the only value is %q", level, Strong)
	}
	return nil
}

func Runtime(cfg *provider.ProviderConfig, driver string) (string, bool) {
	if cfg == nil {
		return "", false
	}
	if driver == provider.MicrosandboxDriver || driver == provider.AppleDriver {
		return driver, true
	}
	repository := strings.TrimPrefix(cfg.Source.Github, "github.com/")
	repository, _, _ = strings.Cut(repository, "@")
	if runtime, ok := officialRepositories[repository]; ok {
		return runtime, true
	}
	if cfg.Isolation == MicroVM {
		return cfg.Name, true
	}
	return "", false
}

func RunsHere(cfg *provider.ProviderConfig, runtime string) bool {
	return runtime == dockerSbx || cfg.Isolation == MicroVM || !cfg.IsMachineProvider()
}

type Candidate struct {
	Provider    string `json:"provider"`
	Runtime     string `json:"runtime"`
	Initialized bool   `json:"initialized"`
}

func Pick(candidates []Candidate) (Candidate, bool) {
	ready := slices.DeleteFunc(slices.Clone(candidates), func(c Candidate) bool {
		return !c.Initialized
	})
	if len(ready) == 0 {
		return Candidate{}, false
	}
	slices.SortFunc(ready, func(a, b Candidate) int {
		if order := rank(a.Runtime) - rank(b.Runtime); order != 0 {
			return order
		}
		return strings.Compare(a.Provider, b.Provider)
	})
	return ready[0], true
}

func rank(runtime string) int {
	if index := slices.Index(preference, runtime); index >= 0 {
		return index
	}
	return len(preference)
}
