package netlimit

import (
	"context"
	"fmt"
)

func writableBindSources(files hostFiles, sources map[string]string, c *container) {
	for _, m := range c.Mounts {
		if m.Type == "bind" && m.RW {
			sources[files.key(m.Source)] = m.Source
		}
	}
}

func (c *container) checkBindSources(
	ctx context.Context,
	files hostFiles,
	writable map[string]string,
) error {
	for _, m := range c.Mounts {
		if m.Type != "bind" {
			continue
		}
		if err := checkBindSource(ctx, files, m.Source, writable); err != nil {
			return err
		}
	}
	return nil
}

func checkBindSource(
	ctx context.Context,
	files hostFiles,
	source string,
	writable map[string]string,
) error {
	clean := files.clean(source)
	resolved, err := files.resolve(ctx, source)
	if err != nil {
		return fmt.Errorf("cannot verify bind source %q: %w", source, err)
	}
	if !files.isAbs(source) || resolved != clean {
		return fmt.Errorf("bind source %q resolves elsewhere (to %q)", source, resolved)
	}
	for dir := clean; files.parent(dir) != dir; {
		dir = files.parent(dir)
		if parent, ok := writable[files.key(dir)]; ok {
			return fmt.Errorf("bind source %q is inside writable bind source %q", source, parent)
		}
	}
	return nil
}

func (c *container) checkOwnBinds(ctx context.Context, files hostFiles) error {
	writable := make(map[string]string)
	writableBindSources(files, writable, c)
	return c.checkBindSources(ctx, files, writable)
}
