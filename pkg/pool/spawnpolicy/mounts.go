package spawnpolicy

import (
	"encoding/csv"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	varRun             = "/var/run"
	dockerDesktop      = "library/containers/com.docker.docker"
	dockerDesktopGroup = "library/group containers/group.com.docker"
	podmanHome         = ".local/share/containers"
)

var (
	urlScheme   = regexp.MustCompile(`^(unix|npipe|file)://`)
	daemonPaths = [...]string{
		"/run",
		"/var/lib",
		"/var/snap",
		"/proc",
		"/dev",
		"/sys",
		"/boot",
		"/root",
		"/etc",
		"/private",
	}
)

func (c *collector) mounts(s Settings) {
	for i, m := range s.Mounts {
		tokens := []string{"type=" + m.Type, "source=" + m.Source, "target=" + m.Target}
		tokens = append(tokens, m.Other...)
		field := indexed("mounts", i)
		if slices.ContainsFunc(tokens, hasDelimiter) {
			c.add(ReasonMount, field)
		}
		c.mountTokens(tokens, field)
	}
	if strings.TrimSpace(s.WorkspaceMount) != "" {
		c.mountSpec(s.WorkspaceMount, "workspaceMount")
	}
}

// hasDelimiter flags text that would split or add keys once Docker parses the joined mount string.
func hasDelimiter(t string) bool { return strings.ContainsAny(t, ",\"\r\n\x00") }

// mountSpec reads a --mount value the way Docker does: one CSV record.
func (c *collector) mountSpec(spec, field string) {
	r := csv.NewReader(strings.NewReader(spec))
	r.FieldsPerRecord = -1
	tokens, err := r.Read()
	if err != nil || strings.ContainsAny(spec, "\r\n") {
		c.add(ReasonMount, field)
		return
	}
	c.mountTokens(tokens, field)
}

// mountTokens refuses every key it does not know, so volume-opt and bind
// propagation cannot smuggle a host path past the source check.
func (c *collector) mountTokens(tokens []string, field string) {
	for _, t := range tokens {
		key, val, _ := strings.Cut(t, "=")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "type":
			mountType := strings.ToLower(strings.TrimSpace(val))
			if !slices.Contains([]string{"", "bind", "volume", "tmpfs"}, mountType) {
				c.add(ReasonMount, field)
			}
		case "source", "src":
			c.hostPath(val, field)
		case "target", "destination", "dst", "readonly", "ro", "rw", "readwrite",
			"consistency", "tmpfs-size", "tmpfs-mode", "volume-nocopy":
		default:
			c.add(ReasonMount, field)
		}
	}
}

func (c *collector) hostPath(src, field string) {
	switch {
	case src == "":
	case unsafeSourceText(src):
		c.add(ReasonMount, field)
	case exposesDaemon(src):
		c.add(ReasonDockerSocket, field)
	case strings.HasPrefix(src, ".") || hasParentSegment(src):
		c.add(ReasonMount, field)
	case c.resolve != nil && strings.HasPrefix(src, "/"):
		c.resolved(src, field)
	}
}

func unsafeSourceText(src string) bool {
	return src != strings.TrimSpace(src) || strings.ContainsFunc(src, unicode.IsControl) ||
		strings.ContainsAny(src, "$`") || strings.HasPrefix(src, "~")
}

// Docker and EvalSymlinks disagree on when to clean parent segments.
func hasParentSegment(src string) bool {
	segments := strings.Split(strings.ReplaceAll(src, `\`, "/"), "/")
	return slices.Contains(segments, "..")
}

func (c *collector) resolved(src, field string) {
	target, err := c.resolve(src)
	switch {
	case err == nil && exposesDaemon(target):
		c.add(ReasonDockerSocket, field)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		c.add(ReasonMount, field)
	}
}

// exposesDaemon reports whether a bind source is a daemon socket, a directory holding one, or /.
func exposesDaemon(src string) bool {
	p := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(src), `\`, "/"))
	p = urlScheme.ReplaceAllString(p, "")
	if strings.HasPrefix(p, "//./") || strings.HasPrefix(p, "//?/") {
		return true
	}
	p = canonicalHostPath(p)
	base := path.Base(p)
	if strings.HasSuffix(base, ".sock") || strings.HasSuffix(base, ".socket") {
		return true
	}
	return slices.ContainsFunc(daemonPaths[:], func(root string) bool {
		return pathsOverlap(p, root)
	}) || exposesUserDaemon(p)
}

func pathsOverlap(a, b string) bool {
	return pathWithin(a, b) || pathWithin(b, a)
}

func pathWithin(p, root string) bool {
	return root == "/" || p == root || strings.HasPrefix(p, root+"/")
}

func exposesUserDaemon(p string) bool {
	if isHomeRoot(p) || hasDaemonDirectory(p) {
		return true
	}
	xdg := absoluteHostPath(os.Getenv("XDG_RUNTIME_DIR"))
	if xdg != "" && pathsOverlap(p, xdg) {
		return true
	}
	tmp := absoluteHostPath(os.Getenv("TMPDIR"))
	if tmp != "" && pathWithin(p, path.Join(tmp, "podman")) {
		return true
	}
	home, _ := os.UserHomeDir()
	return overlapsHomeDaemon(p, absoluteHostPath(home)) || overlapsOtherUserDaemon(p)
}

func overlapsHomeDaemon(p, home string) bool {
	if home == "" {
		return false
	}
	if pathWithin(home, p) {
		return true
	}
	return slices.ContainsFunc(
		[]string{dockerDesktop, dockerDesktopGroup, podmanHome},
		func(dir string) bool {
			return pathsOverlap(p, path.Join(home, dir))
		},
	)
}

func overlapsOtherUserDaemon(p string) bool {
	parent, rest, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	_, suffix, ok := strings.Cut(rest, "/")
	if !ok {
		return false
	}
	switch parent {
	case "users":
		return pathsOverlap("/"+suffix, "/"+dockerDesktop)
	case "home":
		return pathsOverlap("/"+suffix, "/"+podmanHome)
	default:
		return false
	}
}

func isHomeRoot(p string) bool {
	const home, users = "/home", "/users"
	parent := path.Dir(p)
	return p == home || p == users || parent == home || parent == users
}

func hasDaemonDirectory(p string) bool {
	for segment := range strings.SplitSeq(p, "/") {
		switch segment {
		case ".docker", ".colima", ".lima", ".rd", ".orbstack":
			return true
		}
	}
	return false
}

func absoluteHostPath(p string) string {
	if !path.IsAbs(p) && !filepath.IsAbs(p) {
		return ""
	}
	return canonicalHostPath(strings.ToLower(strings.ReplaceAll(p, `\`, "/")))
}

// canonicalHostPath cleans the path, drops the /private prefix, and maps
// /var/run onto /run, which is a link to it on Linux.
func canonicalHostPath(p string) string {
	p = path.Clean(p)
	if rest, ok := strings.CutPrefix(p, "/private/"); ok {
		p = "/" + rest
	}
	if p == varRun || strings.HasPrefix(p, varRun+"/") {
		p = "/run" + strings.TrimPrefix(p, varRun)
	}
	return path.Clean("/" + strings.TrimPrefix(p, "/"))
}
