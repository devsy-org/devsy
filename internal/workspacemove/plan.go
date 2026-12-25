package workspacemove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

type inspectedContainer struct {
	ID              string            `json:"Id"`
	Name            string            `json:"Name"`
	Image           string            `json:"Image"`
	State           inspectedState    `json:"State"`
	Config          inspectedConfig   `json:"Config"`
	HostConfig      inspectedHost     `json:"HostConfig"`
	Mounts          []inspectedMount  `json:"Mounts"`
	NetworkSettings inspectedNetworks `json:"NetworkSettings"`
}

type inspectedState struct {
	Running bool `json:"Running"`
	Pid     int  `json:"Pid"`
}

type inspectedConfig struct {
	Hostname    string               `json:"Hostname"`
	Tty         bool                 `json:"Tty"`
	OpenStdin   bool                 `json:"OpenStdin"`
	Labels      map[string]string    `json:"Labels"`
	Healthcheck *inspectedHealthTest `json:"Healthcheck"`
}

type inspectedHealthTest struct {
	Test []string `json:"Test"`
}

type inspectedHost struct {
	NetworkMode   string                     `json:"NetworkMode"`
	Privileged    bool                       `json:"Privileged"`
	Init          *bool                      `json:"Init"`
	ShmSize       int64                      `json:"ShmSize"`
	RestartPolicy inspectedRestart           `json:"RestartPolicy"`
	CapAdd        []string                   `json:"CapAdd"`
	SecurityOpt   []string                   `json:"SecurityOpt"`
	ExtraHosts    []string                   `json:"ExtraHosts"`
	Tmpfs         map[string]string          `json:"Tmpfs"`
	PortBindings  map[string][]inspectedPort `json:"PortBindings"`
}

type inspectedRestart struct {
	Name string `json:"Name"`
}

type inspectedPort struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type inspectedMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}

type inspectedNetworks struct {
	Networks map[string]inspectedEndpoint `json:"Networks"`
}

type inspectedEndpoint struct {
	Aliases []string `json:"Aliases"`
}

type PlanOptions struct {
	ID          string
	Selector    string
	Source      Host
	Target      Host
	HelperImage string
	PathMap     map[string]string
	JournalPath string
	KeepImages  bool
	SetAside    bool
	Labels      map[string]string
}

func BuildPlan(ctx context.Context, opts PlanOptions) (*Journal, error) {
	ids, err := opts.Source.Run(
		ctx,
		"ps",
		"-a",
		"-q",
		"--no-trunc",
		"--filter",
		"label="+opts.Selector,
	)
	if err != nil {
		return nil, err
	}
	if ids == "" {
		return nil, fmt.Errorf(
			"%w: no containers on %s match label %s",
			ErrNoContainers, opts.Source.Name, opts.Selector,
		)
	}
	raw, err := opts.Source.Run(ctx, append([]string{"inspect"}, strings.Fields(ids)...)...)
	if err != nil {
		return nil, err
	}
	var inspected []inspectedContainer
	if err := json.Unmarshal([]byte(raw), &inspected); err != nil {
		return nil, fmt.Errorf("parse container inspect output: %w", err)
	}
	sort.Slice(inspected, func(a, b int) bool { return inspected[a].Name < inspected[b].Name })

	journal := &Journal{
		ID:          opts.ID,
		Selector:    opts.Selector,
		Source:      opts.Source,
		Target:      opts.Target,
		HelperImage: opts.HelperImage,
		KeepImages:  opts.KeepImages,
		SetAside:    opts.SetAside,
		Labels:      opts.Labels,
		State:       StatePlanned,
		path:        opts.JournalPath,
	}
	journal.Fingerprint, err = Fingerprint(ctx, opts.Source, opts.Selector)
	if err != nil {
		return nil, err
	}
	builder := &planBuilder{journal: journal, opts: opts, seen: map[string]bool{}}
	for i := range inspected {
		if err := builder.addContainer(ctx, &inspected[i]); err != nil {
			return nil, err
		}
	}
	return journal, nil
}

func Fingerprint(ctx context.Context, host Host, selector string) (string, error) {
	ids, err := host.Run(ctx, "ps", "-a", "-q", "--no-trunc", "--filter", "label="+selector)
	if err != nil || ids == "" {
		return "", err
	}
	args := append([]string{
		"inspect", "--format",
		"{{.Id}} {{.Image}} {{range .Mounts}}{{.Type}}:{{.Source}}:{{.Destination}} {{end}}",
	}, strings.Fields(ids)...)
	out, err := host.Run(ctx, args...)
	if err != nil {
		return "", err
	}
	lines := strings.Split(out, "\n")
	sort.Strings(lines)
	return strings.Join(lines, "\n"), nil
}

type planBuilder struct {
	journal *Journal
	opts    PlanOptions
	seen    map[string]bool
}

func (b *planBuilder) addContainer(ctx context.Context, c *inspectedContainer) error {
	plan := b.newContainerPlan(c)
	if strings.HasPrefix(plan.NetworkMode, "container:") {
		return fmt.Errorf(
			"container %s shares another container's network, which is not supported", plan.Name,
		)
	}
	if err := b.addMounts(ctx, c, &plan); err != nil {
		return err
	}
	if err := b.addNetworks(ctx, c, &plan); err != nil {
		return err
	}
	plan.CreateArgs = createArgs(c, &plan, b.journal.ID)
	if c.State.Running {
		plan.Processes = b.processes(ctx, c)
	}
	b.journal.Containers = append(b.journal.Containers, plan)
	return nil
}

func (b *planBuilder) newContainerPlan(c *inspectedContainer) ContainerPlan {
	name := strings.TrimPrefix(c.Name, "/")
	health := c.Config.Healthcheck
	plan := ContainerPlan{
		ID:          c.ID,
		Name:        name,
		Image:       c.Image,
		MoveImage:   fmt.Sprintf("devsy-move/%s:%s", b.journal.ID, strings.ToLower(name)),
		WasRunning:  c.State.Running,
		HasHealth:   health != nil && len(health.Test) > 0 && health.Test[0] != "NONE",
		Labels:      c.Config.Labels,
		NetworkMode: c.HostConfig.NetworkMode,
	}
	if b.opts.KeepImages {
		plan.MoveImage = c.Image
	}
	return plan
}

func (b *planBuilder) processes(ctx context.Context, c *inspectedContainer) []string {
	top, err := b.opts.Source.Run(ctx, "top", c.ID, "-eo", "pid,args")
	if err != nil {
		return nil
	}
	return withoutMain(strings.Split(top, "\n"), c.State.Pid)
}

func withoutMain(top []string, main int) []string {
	var processes []string
	for _, line := range top[1:] {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] != strconv.Itoa(main) {
			processes = append(processes, line)
		}
	}
	return processes
}

func (b *planBuilder) addMounts(
	ctx context.Context,
	c *inspectedContainer,
	plan *ContainerPlan,
) error {
	for _, m := range c.Mounts {
		if err := b.addMount(ctx, m, plan); err != nil {
			return err
		}
	}
	return nil
}

func (b *planBuilder) addMount(ctx context.Context, m inspectedMount, plan *ContainerPlan) error {
	mount := MountPlan{Type: m.Type, Destination: m.Destination, ReadOnly: !m.RW}
	switch m.Type {
	case kindVolume:
		mount.Source, mount.Target = m.Name, m.Name
		if err := b.addVolume(ctx, m.Name); err != nil {
			return err
		}
	case "bind":
		mount.Source = m.Source
		mount.Target = mapPath(m.Source, b.opts.PathMap)
		if strings.HasSuffix(m.Source, ".sock") {
			mount.Target = m.Source
		}
		copied, err := b.addBind(ctx, plan.Name, mount)
		if err != nil || !copied {
			return err
		}
	default:
		b.journal.NotMoved = append(b.journal.NotMoved,
			fmt.Sprintf("%s: %s mount at %s", plan.Name, m.Type, m.Destination))
		return nil
	}
	plan.Mounts = append(plan.Mounts, mount)
	return nil
}

func (b *planBuilder) addVolume(ctx context.Context, name string) error {
	if b.seen["volume:"+name] {
		return nil
	}
	b.seen["volume:"+name] = true
	raw, err := b.opts.Source.Run(ctx,
		kindVolume, "inspect", "--format", "{{json .Labels}}|{{.Driver}}", name)
	if err != nil {
		return err
	}
	labelsJSON, driver, _ := strings.Cut(raw, "|")
	if driver != "local" {
		return fmt.Errorf("volume %s uses driver %s; only local volumes can move", name, driver)
	}
	labels := map[string]string{}
	_ = json.Unmarshal([]byte(labelsJSON), &labels)
	b.journal.Volumes = append(b.journal.Volumes, VolumePlan{Name: name, Labels: labels})
	return nil
}

func (b *planBuilder) addBind(
	ctx context.Context,
	container string,
	mount MountPlan,
) (bool, error) {
	if strings.HasSuffix(mount.Source, ".sock") {
		b.journal.NotMoved = append(
			b.journal.NotMoved,
			fmt.Sprintf(
				"%s: socket %s is mounted from the target machine as is",
				container,
				mount.Source,
			),
		)
		return true, nil
	}
	if b.seen["bind:"+mount.Source] {
		return true, nil
	}
	b.seen["bind:"+mount.Source] = true
	kind, err := b.opts.Source.Run(
		ctx,
		argRun,
		argRemove,
		argNetwork,
		argNone,
		"-v",
		path.Dir(mount.Source)+":/p:ro",
		b.opts.HelperImage,
		"sh",
		"-c",
		`if [ -d "/p/$0" ]; then echo dir; elif [ -e "/p/$0" ]; then echo other; else echo missing; fi`,
		path.Base(mount.Source),
	)
	if err != nil {
		return false, fmt.Errorf("look at %s on %s: %w", mount.Source, b.opts.Source.Name, err)
	}
	return b.classifyBind(container, mount, kind)
}

func (b *planBuilder) classifyBind(container string, mount MountPlan, kind string) (bool, error) {
	switch kind {
	case "dir":
		b.journal.Binds = append(
			b.journal.Binds,
			BindPlan{Source: mount.Source, Target: mount.Target},
		)
		return true, nil
	case "missing":
		return false, fmt.Errorf(
			"%s is mounted into %s but no longer exists on %s",
			mount.Source, container, b.opts.Source.Name,
		)
	}
	b.journal.NotMoved = append(b.journal.NotMoved,
		fmt.Sprintf("%s: %s is not a directory and is not copied", container, mount.Source))
	return false, nil
}

func (b *planBuilder) addNetworks(
	ctx context.Context,
	c *inspectedContainer,
	plan *ContainerPlan,
) error {
	for _, name := range sortedKeys(c.NetworkSettings.Networks) {
		if name == "bridge" || name == "host" || name == argNone {
			continue
		}
		attachment := NetworkAttachment{Name: name}
		for _, alias := range c.NetworkSettings.Networks[name].Aliases {
			if !strings.HasPrefix(c.ID, alias) {
				attachment.Aliases = append(attachment.Aliases, alias)
			}
		}
		plan.Networks = append(plan.Networks, attachment)
		if err := b.addNetwork(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

func (b *planBuilder) addNetwork(ctx context.Context, name string) error {
	if b.seen["network:"+name] {
		return nil
	}
	b.seen["network:"+name] = true
	raw, err := b.opts.Source.Run(ctx,
		kindNetwork, "inspect", "--format", "{{json .Labels}}|{{.Driver}}", name)
	if err != nil {
		return err
	}
	labelsJSON, driver, _ := strings.Cut(raw, "|")
	labels := map[string]string{}
	_ = json.Unmarshal([]byte(labelsJSON), &labels)
	b.journal.Networks = append(b.journal.Networks,
		NetworkPlan{Name: name, Driver: driver, Labels: labels})
	return nil
}

func mapPath(source string, pathMap map[string]string) string {
	best := ""
	for from := range pathMap {
		if (source == from || strings.HasPrefix(source, strings.TrimSuffix(from, "/")+"/")) &&
			len(from) > len(best) {
			best = from
		}
	}
	if best == "" {
		return source
	}
	return pathMap[best] + strings.TrimPrefix(source, best)
}

func createArgs(c *inspectedContainer, plan *ContainerPlan, moveID string) []string {
	args := []string{argCreate, "--name", plan.Name, "--label", LabelMoveID + "=" + moveID}
	if c.Config.Hostname != "" && !strings.HasPrefix(c.ID, c.Config.Hostname) {
		args = append(args, "--hostname", c.Config.Hostname)
	}
	if c.Config.Tty {
		args = append(args, "--tty")
	}
	if c.Config.OpenStdin {
		args = append(args, "--interactive")
	}
	args = append(args, hostConfigArgs(c)...)
	for _, key := range carriedLabels(c.Config.Labels) {
		args = append(args, argLabel, key+"="+c.Config.Labels[key])
	}
	for _, m := range plan.Mounts {
		spec := fmt.Sprintf("type=%s,src=%s,dst=%s", m.Type, m.Target, m.Destination)
		if m.ReadOnly {
			spec += ",readonly"
		}
		args = append(args, "--mount", spec)
	}
	args = append(args, networkArgs(plan)...)
	return append(args, plan.MoveImage)
}

func hostConfigArgs(c *inspectedContainer) []string {
	host := c.HostConfig
	args := flagArgs(&host)
	for _, capability := range host.CapAdd {
		args = append(args, "--cap-add", capability)
	}
	for _, opt := range host.SecurityOpt {
		args = append(args, "--security-opt", opt)
	}
	for _, extra := range host.ExtraHosts {
		args = append(args, "--add-host", extra)
	}
	for _, dst := range sortedKeys(host.Tmpfs) {
		spec := dst
		if host.Tmpfs[dst] != "" {
			spec += ":" + host.Tmpfs[dst]
		}
		args = append(args, "--tmpfs", spec)
	}
	return append(args, publishArgs(host.PortBindings)...)
}

func flagArgs(host *inspectedHost) []string {
	var args []string
	if host.Privileged {
		args = append(args, "--privileged")
	}
	if host.Init != nil && *host.Init {
		args = append(args, "--init")
	}
	if host.ShmSize > 0 {
		args = append(args, "--shm-size", fmt.Sprint(host.ShmSize))
	}
	if policy := host.RestartPolicy.Name; policy != "" && policy != "no" {
		args = append(args, "--restart", policy)
	}
	return args
}

func publishArgs(bindings map[string][]inspectedPort) []string {
	var args []string
	for _, port := range sortedKeys(bindings) {
		for _, binding := range bindings[port] {
			spec := binding.HostPort + ":" + port
			if binding.HostIP != "" {
				spec = binding.HostIP + ":" + spec
			}
			args = append(args, "--publish", spec)
		}
	}
	return args
}

func networkArgs(plan *ContainerPlan) []string {
	switch {
	case plan.NetworkMode == "host" || plan.NetworkMode == argNone:
		return []string{"--network", plan.NetworkMode}
	case len(plan.Networks) == 0:
		return nil
	}
	first := plan.Networks[0]
	args := []string{"--network", first.Name}
	for _, alias := range first.Aliases {
		args = append(args, "--network-alias", alias)
	}
	return args
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

var ErrNoContainers = errors.New("the workspace has no containers")

func carriedLabels(labels map[string]string) []string {
	keys := make([]string, 0, len(labels))
	for _, key := range sortedKeys(labels) {
		if key != LabelMoveID && key != LabelMoveHelper {
			keys = append(keys, key)
		}
	}
	return keys
}
