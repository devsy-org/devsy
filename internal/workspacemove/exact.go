package workspacemove

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"maps"
	"net"
	"path"
	"sort"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
)

func (h Host) api() (*client.Client, error) {
	return client.NewClientWithOpts(
		client.WithHost("http://docker.invalid"),
		client.WithDialContext(func(ctx context.Context, _, _ string) (net.Conn, error) {
			return h.dial(ctx)
		}),
		client.WithAPIVersionNegotiation(),
	)
}

type clientPair struct {
	source, target *client.Client
}

func (p clientPair) Close() {
	_ = p.source.Close()
	_ = p.target.Close()
}

func (e *Engine) clients() (clientPair, error) {
	source, err := e.Journal.Source.api()
	if err != nil {
		return clientPair{}, err
	}
	target, err := e.Journal.Target.api()
	if err != nil {
		_ = source.Close()
		return clientPair{}, err
	}
	return clientPair{source: source, target: target}, nil
}

func (e *Engine) createExact(ctx context.Context, c ContainerPlan) error {
	pair, err := e.clients()
	if err != nil {
		return err
	}
	defer pair.Close()
	inspected, err := pair.source.ContainerInspect(ctx, c.ID)
	if err != nil {
		return err
	}
	hostConfig := inspected.HostConfig
	e.remapMounts(hostConfig, c)
	if err := e.checkDeletes(ctx, pair.source, c); err != nil {
		return err
	}

	endpoints := map[string]*network.EndpointSettings{}
	for _, attachment := range c.Networks {
		endpoints[attachment.Name] = &network.EndpointSettings{Aliases: attachment.Aliases}
	}
	_, err = pair.target.ContainerCreate(ctx, e.targetConfig(inspected.Config, c), hostConfig,
		&network.NetworkingConfig{EndpointsConfig: endpoints}, nil, c.Name)
	if err != nil {
		return fmt.Errorf("create %s on %s: %w", c.Name, e.Journal.Target.Name, err)
	}
	return nil
}

func (e *Engine) targetConfig(config *container.Config, c ContainerPlan) *container.Config {
	config.Image = c.MoveImage
	if generatedHostname(c.ID, config.Hostname) {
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
	maps.Copy(config.Labels, c.Relabel)
	return config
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

func (e *Engine) layerChanges(
	ctx context.Context,
	source *client.Client,
	c ContainerPlan,
) (*layerChanges, error) {
	diff, err := source.ContainerDiff(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	sorter := &changeSorter{source: source, container: c, whole: addedWhole(diff, c.Mounts)}
	for _, change := range diff {
		if underMount(change.Path, c.Mounts) {
			continue
		}
		if err := sorter.add(ctx, change); err != nil {
			return nil, err
		}
	}
	sort.Strings(sorter.changes.roots)
	return &sorter.changes, nil
}

func addedWhole(diff []container.FilesystemChange, mounts []MountPlan) map[string]bool {
	whole := map[string]bool{}
	for _, change := range diff {
		if change.Kind == container.ChangeAdd && !holdsMount(change.Path, mounts) {
			whole[change.Path] = true
		}
	}
	return whole
}

type changeSorter struct {
	source    *client.Client
	container ContainerPlan
	whole     map[string]bool
	changes   layerChanges
}

func (s *changeSorter) add(ctx context.Context, change container.FilesystemChange) error {
	switch change.Kind {
	case container.ChangeDelete:
		s.changes.deleted = append(s.changes.deleted, change.Path)
	case container.ChangeAdd:
		if s.whole[change.Path] && !s.whole[path.Dir(change.Path)] {
			s.changes.roots = append(s.changes.roots, change.Path)
		}
	case container.ChangeModify:
		stat, err := s.source.ContainerStatPath(ctx, s.container.ID, change.Path)
		if err != nil {
			return err
		}
		if stat.Mode.IsDir() {
			s.changes.skipped = append(s.changes.skipped, change.Path)
			return nil
		}
		s.changes.roots = append(s.changes.roots, change.Path)
	}
	return nil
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

type layerCopy struct {
	clientPair

	container ContainerPlan
	step      *Step
	hasher    hash.Hash
	limit     int64
}

func (e *Engine) copyLayer(ctx context.Context, c ContainerPlan, step *Step) error {
	pair, err := e.clients()
	if err != nil {
		return err
	}
	defer pair.Close()
	changes, err := e.layerChanges(ctx, pair.source, c)
	if err != nil {
		return err
	}
	layer := &layerCopy{
		clientPair: pair, container: c, step: step,
		hasher: sha256.New(), limit: e.cut("copy-layer:" + c.Name),
	}
	if err := layer.copy(ctx, changes); err != nil {
		return err
	}
	step.SHA256 = hex.EncodeToString(layer.hasher.Sum(nil))
	return layer.check(ctx, changes)
}

func (l *layerCopy) copy(ctx context.Context, changes *layerChanges) error {
	for _, root := range changes.roots {
		if err := l.copyRoot(ctx, root); err != nil {
			return err
		}
	}
	for _, dir := range changes.skipped {
		if err := l.copyDirectoryEntry(ctx, dir); err != nil {
			return err
		}
	}
	return nil
}

func (l *layerCopy) copyRoot(ctx context.Context, root string) error {
	name := l.container.Name
	stream, _, err := l.source.CopyFromContainer(ctx, l.container.ID, root)
	if err != nil {
		return fmt.Errorf("read %s from %s: %w", root, name, err)
	}
	counted := &countingReader{reader: io.TeeReader(stream, l.hasher), limit: l.limit}
	err = l.target.CopyToContainer(ctx, name, path.Dir(root), counted,
		container.CopyToContainerOptions{AllowOverwriteDirWithFile: true})
	_ = stream.Close()
	if err == nil && counted.cut {
		err = ErrStreamCut
	}
	if err != nil {
		return fmt.Errorf("write %s into %s: %w", root, name, err)
	}
	l.step.Bytes += counted.read
	return nil
}

func (l *layerCopy) copyDirectoryEntry(ctx context.Context, dir string) error {
	if dir == "/" {
		return nil
	}
	name := l.container.Name
	entry, err := l.directoryHeader(ctx, dir)
	if err != nil {
		return fmt.Errorf("read %s from %s: %w", dir, name, err)
	}
	err = l.target.CopyToContainer(
		ctx,
		name,
		path.Dir(dir),
		entry,
		container.CopyToContainerOptions{},
	)
	if err != nil {
		return fmt.Errorf("set owner and mode of %s in %s: %w", dir, name, err)
	}
	return nil
}

func (l *layerCopy) directoryHeader(ctx context.Context, dir string) (*bytes.Buffer, error) {
	stream, _, err := l.source.CopyFromContainer(ctx, l.container.ID, dir)
	if err != nil {
		return nil, err
	}
	header, err := tar.NewReader(stream).Next()
	_ = stream.Close()
	if err != nil {
		return nil, err
	}
	header.Name = path.Base(dir) + "/"
	entry := &bytes.Buffer{}
	writer := tar.NewWriter(entry)
	if err := writer.WriteHeader(header); err != nil {
		return nil, err
	}
	return entry, writer.Close()
}

func (l *layerCopy) check(ctx context.Context, changes *layerChanges) error {
	arrived, err := l.target.ContainerDiff(ctx, l.container.Name)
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
			return fmt.Errorf("%s did not arrive in %s", root, l.container.Name)
		}
	}
	l.step.Proof = fmt.Sprintf(
		"%d paths copied, %d deleted from the image", len(changes.roots), len(changes.deleted),
	)
	return nil
}

func (e *Engine) checkDeletes(ctx context.Context, source *client.Client, c ContainerPlan) error {
	if c.WasRunning {
		return nil
	}
	changes, err := e.layerChanges(ctx, source, c)
	if err != nil || len(changes.deleted) == 0 {
		return err
	}
	return fmt.Errorf(
		"%s is stopped and has files deleted from its image, which cannot be repeated "+
			"on a kept image: start it first, or move without --keep-images", c.Name,
	)
}

func (e *Engine) applyDeletes(ctx context.Context, source *client.Client, c ContainerPlan) error {
	changes, err := e.layerChanges(ctx, source, c)
	if err != nil || len(changes.deleted) == 0 {
		return err
	}
	args := append([]string{"exec", "--user", "0", c.Name, "rm", "-rf", "--"}, changes.deleted...)
	if _, err := e.Journal.Target.Run(ctx, args...); err != nil {
		return fmt.Errorf("delete the files %s had deleted from its image: %w", c.Name, err)
	}
	_, err = e.Journal.Target.Run(ctx, "restart", c.Name)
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
