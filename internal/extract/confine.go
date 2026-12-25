package extract

import (
	"archive/tar"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// maxSymlinkHops bounds symlink expansion while resolving one path.
const maxSymlinkHops = 255

// confiner checks that every path an extraction touches, after following the
// symlinks that already exist on disk, stays inside the destination root.
// withinDir alone is lexical: "a/b/.." is read as "a" even when a/b is a
// symlink to "..", so it cannot see links planted by earlier entries.
type confiner struct {
	// real is the absolute, symlink-free form of the destination.
	real string
}

func newConfiner(dest string) (*confiner, error) {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return nil, fmt.Errorf("resolve destination %s: %w", dest, err)
	}
	physical, err := resolvePhysical("", abs)
	if err != nil {
		return nil, fmt.Errorf("resolve destination %s: %w", dest, err)
	}
	return &confiner{real: physical}, nil
}

// resolve returns path (relative to base, or absolute) with existing symlinks
// followed, and fails if the result leaves the destination.
func (c *confiner) resolve(base, path string) (string, error) {
	resolved, err := resolvePhysical(base, path)
	if err != nil {
		return "", err
	}
	if !withinDir(resolved, c.real) {
		return "", fmt.Errorf("%s resolves outside destination", path)
	}
	return resolved, nil
}

// checkEntry validates every path the entry will write: its parent directory,
// its own path when it is written through (files, directories), and the
// target of a symlink or hard link. It runs before anything is created.
func (c *confiner) checkEntry(header *tar.Header, target entryTarget, options *Options) error {
	if err := c.checkEntryPaths(header, target, options); err != nil {
		return fmt.Errorf("path traversal detected: %s: %w", header.Name, err)
	}
	return nil
}

func (c *confiner) checkEntryPaths(
	header *tar.Header, target entryTarget, options *Options,
) error {
	out, err := filepath.Abs(target.outFileName)
	if err != nil {
		return err
	}
	if header.Typeflag == tar.TypeDir {
		return c.checkDirEntry(out)
	}
	parent, err := c.resolve("", filepath.Dir(out))
	if err != nil {
		return err
	}

	switch header.Typeflag {
	case tar.TypeSymlink:
		_, err = c.resolve(parent, header.Linkname)
	case tar.TypeLink:
		err = c.checkHardLinkSource(resolveLinkTarget(header, target, options))
	default:
		// os.OpenFile and os.MkdirAll follow a symlink at the leaf.
		_, err = c.resolve("", out)
	}
	return err
}

// checkHardLinkSource confines the source of a hard link and rejects a symlink
// source: on Linux os.Link links the symlink itself, so a relative target that
// was inside the destination at its old location can resolve outside it at the
// new one. Rejecting is simpler than re-resolving the target at the new path.
func (c *confiner) checkHardLinkSource(source string) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	if _, err = c.resolve("", source); err != nil {
		return err
	}
	info, err := os.Lstat(source)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("hard link source %s is a symlink", source)
	}
	return nil
}

// checkDirEntry validates a directory entry. Archives commonly open with an
// entry for the root itself ("./", or "top/" under StripLevels): that path is
// the destination, so its parent legitimately lies outside it.
func (c *confiner) checkDirEntry(out string) error {
	resolved, err := c.resolve("", out)
	if err != nil || resolved == c.real {
		return err
	}
	_, err = c.resolve("", filepath.Dir(out))
	return err
}

// resolvePhysical resolves path like realpath(3), except that components that
// do not exist yet are kept as written. A relative path starts at base, which
// must itself be absolute. A ".." after a missing component is rejected:
// whether it is safe depends on a link that a later entry may still create.
func resolvePhysical(base, path string) (string, error) {
	w := &walker{cur: base, original: path}
	w.queue = splitComponents(w.jump(path))
	for len(w.queue) > 0 {
		if err := w.step(); err != nil {
			return "", err
		}
	}
	return w.cur, nil
}

// walker is the state of one resolvePhysical call: the resolved prefix, the
// components still to process, and the symlinks followed so far.
type walker struct {
	cur      string
	queue    []string
	hops     int
	original string
}

// jump moves cur to the volume root for an absolute path and returns the
// remainder; a relative path is returned unchanged.
func (w *walker) jump(path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	volume := filepath.VolumeName(path)
	w.cur = volume + string(os.PathSeparator)
	return path[len(volume):]
}

func (w *walker) step() error {
	name := w.queue[0]
	w.queue = w.queue[1:]
	switch name {
	case "", ".":
		return nil
	case "..":
		w.cur = filepath.Dir(w.cur)
		return nil
	}
	return w.enter(name)
}

func (w *walker) enter(name string) error {
	next := filepath.Join(w.cur, name)
	info, err := os.Lstat(next)
	if errors.Is(err, fs.ErrNotExist) {
		w.cur, err = joinMissing(next, w.queue)
		w.queue = nil
		return err
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		w.cur = next
		return nil
	}
	return w.follow(next)
}

// follow replaces the symlink at link with its target in the queue.
func (w *walker) follow(link string) error {
	if w.hops++; w.hops > maxSymlinkHops {
		return fmt.Errorf("too many symlinks resolving %s", w.original)
	}
	target, err := os.Readlink(link)
	if err != nil {
		return err
	}
	w.queue = append(splitComponents(w.jump(target)), w.queue...)
	return nil
}

// joinMissing appends the remaining components to a path whose first
// component does not exist.
func joinMissing(missing string, rest []string) (string, error) {
	if slices.Contains(rest, "..") {
		return "", fmt.Errorf("%s: parent reference after a missing component", missing)
	}
	return filepath.Join(append([]string{missing}, rest...)...), nil
}

func splitComponents(path string) []string {
	return strings.Split(filepath.ToSlash(path), "/")
}
