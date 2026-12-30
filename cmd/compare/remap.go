package compare

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/compare"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

type providerRemap struct {
	from string
	to   string
}

func newRemapProviderCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var remap providerRemap
	cmd := &cobra.Command{
		Use:   "remap-provider <name> --from OLD --to NEW",
		Short: "Update a saved comparison after a provider rename",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := remap.validateNames(); err != nil {
				return err
			}
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			return s.remapProvider(args[0], remap)
		},
	}
	cliflags.Add(cmd,
		cliflags.String(&remap.from, names.From, "", "Previous provider name (required)"),
		cliflags.String(&remap.to, "to", "", "Renamed provider name (required)"),
	)
	return cmd
}

func (r providerRemap) validateNames() error {
	if !validProviderName(r.from) {
		return fmt.Errorf("invalid --from provider name %q", r.from)
	}
	if !validProviderName(r.to) {
		return fmt.Errorf("invalid --to provider name %q", r.to)
	}
	if r.from == r.to {
		return fmt.Errorf("--from and --to must name different providers")
	}
	return nil
}

func (s *session) remapProvider(name string, remap providerRemap) error {
	unlock, err := s.store.Lock(name)
	if err != nil {
		return err
	}
	defer unlock()

	c, err := s.store.Load(name)
	if err != nil {
		return err
	}
	if c.Name != name {
		return fmt.Errorf("comparison %q contains state for %q", name, c.Name)
	}
	pm := config.NewReadOnlyPathManager()
	if err := remap.validateProviders(pm, s.context); err != nil {
		return err
	}
	if err := remap.placements(pm, s.context, c); err != nil {
		return err
	}
	return s.store.Save(c)
}

func (r providerRemap) validateProviders(pm config.PathManager, contextName string) error {
	_, err := provider.LoadProviderConfigWithPathManager(pm, contextName, r.from)
	if err == nil {
		return fmt.Errorf("old provider %q is still installed in context %q", r.from, contextName)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check old provider %q: %w", r.from, err)
	}
	_, err = provider.LoadProviderConfigWithPathManager(pm, contextName, r.to)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("new provider %q is not installed in context %q", r.to, contextName)
	}
	if err != nil {
		return fmt.Errorf("load new provider %q: %w", r.to, err)
	}
	cfg, err := config.LoadConfigWithPathManager(pm, contextName, "")
	if err != nil {
		return err
	}
	if state := cfg.Current().Providers[r.to]; state == nil || !state.Initialized {
		return fmt.Errorf(
			"provider %q is not initialized, run 'devsy provider init %s' first",
			r.to,
			r.to,
		)
	}
	return nil
}

func (r providerRemap) placements(
	pm config.PathManager,
	contextName string,
	c *compare.Comparison,
) error {
	matched := c.Options.Provider == r.from
	for _, candidate := range c.Candidates {
		if c.ProviderFor(candidate) != r.from {
			continue
		}
		if err := r.checkWorkspace(pm, contextName, candidate.Workspace); err != nil {
			return fmt.Errorf("candidate %q: %w", candidate.ID, err)
		}
		if candidate.Provider == r.from {
			candidate.Provider = r.to
		}
		matched = true
	}
	if !matched {
		return fmt.Errorf("comparison %q has no placements for provider %q", c.Name, r.from)
	}
	if c.Options.Provider == r.from {
		c.Options.Provider = r.to
	}
	return nil
}

func (r providerRemap) checkWorkspace(pm config.PathManager, contextName, id string) error {
	if id == "" {
		return nil
	}
	ws, err := provider.LoadWorkspaceConfigWithPathManager(pm, contextName, id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read workspace %q: %w", id, err)
	}
	if ws.Provider.Name != r.to {
		return fmt.Errorf(
			"workspace %q records provider %q, expected %q",
			id,
			ws.Provider.Name,
			r.to,
		)
	}
	return nil
}
