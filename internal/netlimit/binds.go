package netlimit

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

func writableBindSources(sources map[string]string, c *container) {
	for _, m := range c.Mounts {
		if m.Type == "bind" && m.RW {
			sources[bindPathKey(m.Source)] = m.Source
		}
	}
}

func bindPathKey(source string) string {
	clean := filepath.Clean(source)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func (c *container) checkBindSources(writable map[string]string) error {
	for _, m := range c.Mounts {
		if m.Type != "bind" {
			continue
		}
		if err := checkBindSource(m.Source, writable); err != nil {
			return err
		}
	}
	return nil
}

func checkBindSource(source string, writable map[string]string) error {
	clean := filepath.Clean(source)
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil {
		return fmt.Errorf("cannot verify bind source %q: %w", source, err)
	}
	if !filepath.IsAbs(source) || resolved != clean {
		return fmt.Errorf("bind source %q resolves elsewhere (to %q)", source, resolved)
	}
	for dir := clean; filepath.Dir(dir) != dir; {
		dir = filepath.Dir(dir)
		if parent, ok := writable[bindPathKey(dir)]; ok {
			return fmt.Errorf("bind source %q is inside writable bind source %q", source, parent)
		}
	}
	return nil
}

func (c *container) checkOwnBinds() error {
	writable := make(map[string]string)
	writableBindSources(writable, c)
	return c.checkBindSources(writable)
}
