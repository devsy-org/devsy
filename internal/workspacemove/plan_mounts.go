package workspacemove

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
)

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
	raw, err := b.opts.Source.Run(ctx, kindVolume, "inspect", "--format",
		`{"driver":{{json .Driver}},"labels":{{json .Labels}}}`, name)
	if err != nil {
		return err
	}
	var volume struct {
		Driver string            `json:"driver"`
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal([]byte(raw), &volume); err != nil {
		return fmt.Errorf("parse volume %s: %w", name, err)
	}
	if volume.Driver != "local" {
		return fmt.Errorf(
			"volume %s uses driver %s; only local volumes can move", name, volume.Driver,
		)
	}
	b.journal.Volumes = append(b.journal.Volumes, VolumePlan{Name: name, Labels: volume.Labels})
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
	b.files = append(b.files, mount.Source)
	return true, nil
}

func (b *planBuilder) keepReference(
	ctx context.Context,
	c *inspectedContainer,
	plan *ContainerPlan,
) {
	ref := c.Config.Image
	if ref == "" || ref == c.Image || strings.Contains(ref, "@") {
		return
	}
	id, err := b.opts.Source.Run(ctx, kindImage, "inspect", "--format", "{{.Id}}", ref)
	if err == nil && id == c.Image {
		plan.MoveImage = ref
	}
}

func (b *planBuilder) settleBinds() {
	all := slices.Concat(b.journal.Binds, b.opts.Extra)
	var binds []BindPlan
	for i, bind := range all {
		if !coveredBy(bind.Source, all, i) {
			binds = append(binds, bind)
		}
	}
	b.journal.Binds = binds
	for _, file := range b.files {
		if !coveredBy(file, binds, -1) {
			b.dropFile(file)
		}
	}
}

func coveredBy(source string, binds []BindPlan, self int) bool {
	for i, bind := range binds {
		if i == self {
			continue
		}
		if strings.HasPrefix(source, strings.TrimSuffix(bind.Source, "/")+"/") {
			return true
		}
		if source == bind.Source && i < self {
			return true
		}
	}
	return false
}

func (b *planBuilder) dropFile(source string) {
	for i := range b.journal.Containers {
		c := &b.journal.Containers[i]
		kept := c.Mounts[:0]
		for _, mount := range c.Mounts {
			if mount.Type != "bind" || mount.Source != source {
				kept = append(kept, mount)
				continue
			}
			b.journal.NotMoved = append(b.journal.NotMoved, fmt.Sprintf(
				"%s: %s is not a directory and is not copied", c.Name, source))
		}
		c.Mounts = kept
	}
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
	return path.Join(pathMap[best], strings.TrimPrefix(source, strings.TrimSuffix(best, "/")))
}
