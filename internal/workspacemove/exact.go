package workspacemove

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
)

func (h Host) api() (*client.Client, error) {
	opts := []client.Opt{client.FromEnv, client.WithAPIVersionNegotiation()}
	if h.DockerHost != "" {
		opts = append(opts, client.WithHost(h.DockerHost))
	}
	return client.NewClientWithOpts(opts...)
}

func (e *Engine) clients() (*client.Client, *client.Client, func(), error) {
	source, err := e.Journal.Source.api()
	if err != nil {
		return nil, nil, nil, err
	}
	target, err := e.Journal.Target.api()
	if err != nil {
		_ = source.Close()
		return nil, nil, nil, err
	}
	return source, target, func() {
		_ = source.Close()
		_ = target.Close()
	}, nil
}

func (e *Engine) createExact(ctx context.Context, c ContainerPlan) error {
	source, target, done, err := e.clients()
	if err != nil {
		return err
	}
	defer done()
	inspected, err := source.ContainerInspect(ctx, c.ID)
	if err != nil {
		return err
	}
	config, hostConfig := inspected.Config, inspected.HostConfig
	config.Image = c.MoveImage
	if strings.HasPrefix(c.ID, config.Hostname) {
		config.Hostname = ""
	}
	if config.Labels == nil {
		config.Labels = map[string]string{}
	}
	config.Labels[LabelMoveID] = e.Journal.ID
	for key, value := range e.Journal.Labels {
		if _, ok := config.Labels[key]; ok {
			config.Labels[key] = value
		}
	}
	e.remapMounts(hostConfig, c)

	endpoints := map[string]*network.EndpointSettings{}
	for _, attachment := range c.Networks {
		endpoints[attachment.Name] = &network.EndpointSettings{Aliases: attachment.Aliases}
	}
	_, err = target.ContainerCreate(ctx, config, hostConfig,
		&network.NetworkingConfig{EndpointsConfig: endpoints}, nil, c.Name)
	if err != nil {
		return fmt.Errorf("create %s on %s: %w", c.Name, e.Journal.Target.Name, err)
	}
	return nil
}

func (e *Engine) remapMounts(hostConfig *container.HostConfig, c ContainerPlan) {
	targets := map[string]string{}
	declared := map[string]bool{}
	for _, m := range c.Mounts {
		targets[m.Source] = m.Target
	}
	for i, bind := range hostConfig.Binds {
		source, rest, _ := strings.Cut(bind, ":")
		destination, _, _ := strings.Cut(rest, ":")
		declared[destination] = true
		if mapped, ok := targets[source]; ok {
			hostConfig.Binds[i] = mapped + ":" + rest
		}
	}
	for i, m := range hostConfig.Mounts {
		declared[m.Target] = true
		if mapped, ok := targets[m.Source]; ok {
			hostConfig.Mounts[i].Source = mapped
		}
	}
	for _, m := range c.Mounts {
		if !declared[m.Destination] {
			hostConfig.Binds = append(hostConfig.Binds, m.Target+":"+m.Destination)
		}
	}
}

type layerChanges struct {
	roots   []string
	deleted []string
	skipped []string
}

func (e *Engine) layerChanges(ctx context.Context, source *client.Client, c ContainerPlan) (*layerChanges, error) {
	diff, err := source.ContainerDiff(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	copiedWhole := map[string]bool{}
	for _, change := range diff {
		if change.Kind == container.ChangeAdd && !holdsMount(change.Path, c.Mounts) {
			copiedWhole[change.Path] = true
		}
	}
	changes := &layerChanges{}
	for _, change := range diff {
		if underMount(change.Path, c.Mounts) {
			continue
		}
		switch change.Kind {
		case container.ChangeDelete:
			changes.deleted = append(changes.deleted, change.Path)
		case container.ChangeAdd:
			if copiedWhole[change.Path] && !copiedWhole[path.Dir(change.Path)] {
				changes.roots = append(changes.roots, change.Path)
			}
		case container.ChangeModify:
			stat, err := source.ContainerStatPath(ctx, c.ID, change.Path)
			if err != nil {
				return nil, err
			}
			if stat.Mode.IsDir() {
				changes.skipped = append(changes.skipped, change.Path)
				continue
			}
			changes.roots = append(changes.roots, change.Path)
		}
	}
	sort.Strings(changes.roots)
	return changes, nil
}

func holdsMount(p string, mounts []MountPlan) bool {
	for _, m := range mounts {
		if strings.HasPrefix(m.Destination, strings.TrimSuffix(p, "/")+"/") {
			return true
		}
	}
	return false
}

func underMount(p string, mounts []MountPlan) bool {
	for _, m := range mounts {
		if p == m.Destination || strings.HasPrefix(p, strings.TrimSuffix(m.Destination, "/")+"/") {
			return true
		}
	}
	return false
}

func (e *Engine) copyLayer(ctx context.Context, c ContainerPlan, step *Step) error {
	source, target, done, err := e.clients()
	if err != nil {
		return err
	}
	defer done()
	changes, err := e.layerChanges(ctx, source, c)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	limit := e.cut("copy-layer:" + c.Name)
	for _, root := range changes.roots {
		stream, _, err := source.CopyFromContainer(ctx, c.ID, root)
		if err != nil {
			return fmt.Errorf("read %s from %s: %w", root, c.Name, err)
		}
		counted := &countingReader{reader: io.TeeReader(stream, hasher), limit: limit}
		err = target.CopyToContainer(ctx, c.Name, path.Dir(root), counted,
			container.CopyToContainerOptions{AllowOverwriteDirWithFile: true})
		_ = stream.Close()
		if err == nil && counted.cut {
			err = ErrStreamCut
		}
		if err != nil {
			return fmt.Errorf("write %s into %s: %w", root, c.Name, err)
		}
		step.Bytes += counted.read
	}
	for _, dir := range changes.skipped {
		if err := copyDirectoryEntry(ctx, source, target, c, dir); err != nil {
			return err
		}
	}
	step.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	return e.checkLayer(ctx, target, c, changes, step)
}

func copyDirectoryEntry(ctx context.Context, source, target *client.Client, c ContainerPlan, dir string) error {
	if dir == "/" {
		return nil
	}
	stream, _, err := source.CopyFromContainer(ctx, c.ID, dir)
	if err != nil {
		return fmt.Errorf("read %s from %s: %w", dir, c.Name, err)
	}
	header, err := tar.NewReader(stream).Next()
	_ = stream.Close()
	if err != nil {
		return fmt.Errorf("read %s from %s: %w", dir, c.Name, err)
	}
	header.Name = path.Base(dir) + "/"
	var entry bytes.Buffer
	writer := tar.NewWriter(&entry)
	if err := writer.WriteHeader(header); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	err = target.CopyToContainer(ctx, c.Name, path.Dir(dir), &entry, container.CopyToContainerOptions{})
	if err != nil {
		return fmt.Errorf("set owner and mode of %s in %s: %w", dir, c.Name, err)
	}
	return nil
}

func (e *Engine) checkLayer(
	ctx context.Context, target *client.Client, c ContainerPlan, changes *layerChanges, step *Step,
) error {
	arrived, err := target.ContainerDiff(ctx, c.Name)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, change := range arrived {
		if change.Kind != container.ChangeDelete {
			present[change.Path] = true
		}
	}
	for _, root := range changes.roots {
		if !present[root] {
			return fmt.Errorf("%s did not arrive in %s", root, c.Name)
		}
	}
	step.Proof = fmt.Sprintf("%d paths copied, %d to delete after start", len(changes.roots), len(changes.deleted))
	return nil
}

func (e *Engine) applyDeletes(ctx context.Context, c ContainerPlan) error {
	source, _, done, err := e.clients()
	if err != nil {
		return err
	}
	defer done()
	changes, err := e.layerChanges(ctx, source, c)
	if err != nil || len(changes.deleted) == 0 {
		return err
	}
	args := append([]string{"exec", "--user", "0", c.Name, "rm", "-rf", "--"}, changes.deleted...)
	_, err = e.Journal.Target.Run(ctx, args...)
	return err
}

type countingReader struct {
	reader io.Reader
	limit  int64
	read   int64
	cut    bool
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.limit > 0 && r.read >= r.limit {
		r.cut = true
		return 0, ErrStreamCut
	}
	n, err := r.reader.Read(p)
	r.read += int64(n)
	if r.limit > 0 && r.read >= r.limit {
		r.cut = true
		return 0, ErrStreamCut
	}
	return n, err
}
