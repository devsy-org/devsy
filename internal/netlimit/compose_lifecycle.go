package netlimit

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
)

var ErrLimitedChange = errors.New(
	"remove the limit on the workspace before rebuilding, recreating, resetting," +
		" building, prebuilding or migrating secret mounts",
)

var ErrLimitedComposeContainer = errors.New(
	"the limited Compose workspace has no reusable dev container; remove the limit first",
)

type ComposeContainers struct {
	project Compose
	found   []container
}

type ComposeDeleteOptions struct {
	RemoveVolumes bool
}

func (c Compose) RequireEmpty(ctx context.Context) error {
	ids, err := c.serviceIDs(ctx, "--all")
	if err != nil {
		return err
	}
	if len(ids) != 0 {
		return fmt.Errorf("Compose project %s still has containers", c.Project)
	}
	return nil
}

func (c Compose) CheckRemoval(ctx context.Context, options ComposeDeleteOptions) error {
	if err := c.RequireEmpty(ctx); err != nil || !options.RemoveVolumes {
		return err
	}
	return c.requireNoVolumes(ctx)
}

func (p ComposeContainers) CheckMissingPrimary(
	ctx context.Context,
	options ComposeDeleteOptions,
) error {
	if len(p.found) != 0 {
		return fmt.Errorf(
			"main container missing; inspect Compose project %q before retrying: services remain",
			p.Name(),
		)
	}
	if !options.RemoveVolumes {
		return nil
	}
	if err := p.project.requireNoVolumes(ctx); err != nil {
		return fmt.Errorf(
			"main container missing; inspect Compose project %q before retrying: %w",
			p.Name(),
			err,
		)
	}
	return nil
}

func (c Compose) requireNoVolumes(ctx context.Context) error {
	volumes, err := c.resourceIDs(ctx, "volume")
	if err != nil {
		return fmt.Errorf("list Compose volumes: %w", err)
	}
	if len(volumes) != 0 {
		return errors.New("project volumes remain; retry without --remove-volumes to keep them")
	}
	return nil
}

func (p ComposeContainers) Name() string { return p.project.Project }

func (p ComposeContainers) CheckLabels(check func(map[string]string) error) error {
	for i := range p.found {
		if err := check(p.found[i].Config.Labels); err != nil {
			return err
		}
	}
	return nil
}

func (p ComposeContainers) Limited() bool {
	for i := range p.found {
		if p.found[i].limitNetwork() != "" {
			return true
		}
	}
	return false
}

func (p ComposeContainers) Start(ctx context.Context, devContainer string) error {
	network := p.networkOf(devContainer)
	if network == "" {
		return ErrLimitedComposeContainer
	}
	ids, err := p.checkStart(ctx, network)
	if err != nil {
		return err
	}
	d := p.project.Docker
	if err := startProxy(ctx, d, network+"-proxy"); err != nil {
		return err
	}
	return runForIDs(ctx, d, []string{"start"}, ids)
}

func (p ComposeContainers) Stop(ctx context.Context) error {
	var ids []string
	for i := range p.found {
		if p.found[i].State.Running {
			ids = append(ids, p.found[i].ID)
		}
	}
	return runForIDs(ctx, p.project.Docker, []string{"stop"}, ids)
}

func (p ComposeContainers) Delete(ctx context.Context, options ComposeDeleteOptions) error {
	d := p.project.Docker
	ids := make([]string, 0, len(p.found))
	for i := range p.found {
		ids = append(ids, p.found[i].ID)
	}
	if err := runForIDs(ctx, d, []string{"rm", "-f"}, ids); err != nil {
		return err
	}
	err := p.removeResources(ctx, "network")
	if options.RemoveVolumes {
		return errors.Join(err, p.removeResources(ctx, "volume"))
	}
	return err
}

func (p ComposeContainers) networkOf(id string) string {
	for i := range p.found {
		if p.found[i].ID == id {
			return p.found[i].limitNetwork()
		}
	}
	return ""
}

func (p ComposeContainers) checkStart(ctx context.Context, network string) ([]string, error) {
	writable := make(map[string]string)
	for i := range p.found {
		writableBindSources(filesOf(p.project.Docker), writable, &p.found[i])
	}
	var stopped []string
	for i := range p.found {
		m := composeMember{container: p.found[i]}
		if _, attached := m.NetworkSettings.Networks[network]; !attached {
			continue
		}
		if err := m.checkLimitedStart(ctx, p.project.Docker, writable); err != nil {
			return nil, m.wrap(err)
		}
		if !m.State.Running {
			stopped = append(stopped, m.ID)
		}
	}
	return stopped, nil
}

func (m *composeMember) checkLimitedStart(
	ctx context.Context,
	d Docker,
	writable map[string]string,
) error {
	if len(m.NetworkSettings.Networks) != 1 {
		return errors.New("it also belongs to a network outside the limit")
	}
	return errors.Join(m.check(ctx, d, nil), m.checkBindSources(ctx, filesOf(d), writable))
}

func (c Compose) resourceIDs(ctx context.Context, resource string) ([]string, error) {
	out, err := c.Docker.Run(ctx, nil, resource, "ls", "-q", "--filter",
		"label="+config.ComposeProjectLabel+"="+c.Project)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func (p ComposeContainers) removeResources(ctx context.Context, resource string) error {
	ids, err := p.project.resourceIDs(ctx, resource)
	if err != nil {
		return err
	}
	return runForIDs(ctx, p.project.Docker, []string{resource, "rm"}, ids)
}

func runForIDs(ctx context.Context, d Docker, command, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := d.Run(ctx, nil, append(command, ids...)...)
	return err
}

func ComposeProjectOnNetwork(ctx context.Context, d Docker, network string) (string, error) {
	out, err := d.Run(ctx, nil, "ps", "--all", "--filter", "network="+network,
		"--filter", "label="+config.ComposeProjectLabel,
		"--format", `{{.Label "com.docker.compose.project"}}`)
	if err != nil {
		return "", err
	}
	var project string
	for name := range strings.FieldsSeq(string(out)) {
		if project != "" && project != name {
			return "", fmt.Errorf(
				"multiple Compose projects are attached to workspace limit %s",
				network,
			)
		}
		project = name
	}
	return project, nil
}
