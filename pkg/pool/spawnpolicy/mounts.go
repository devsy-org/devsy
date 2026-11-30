package spawnpolicy

import (
	"encoding/csv"
	"errors"
	"io/fs"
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
	if src == "" {
		return
	}
	if reason := c.sourceReason(src); reason != "" {
		c.add(reason, field)
		return
	}
	if c.resolve != nil && strings.HasPrefix(src, "/") {
		c.resolved(src, field)
	}
}

// sourceReason judges the source as written, before any symlink is followed.
func (c *collector) sourceReason(src string) Reason {
	host := c.hostPaths()
	switch {
	case unsafeSourceText(src):
		return ReasonMount
	case exposesDaemonOn(src, host):
		return ReasonDockerSocket
	case systemPath(src, host):
		return ReasonSystemPath
	case strings.HasPrefix(src, ".") || hasParentSegment(src):
		return ReasonMount
	}
	return ""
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

// resolved checks where the source really points, against the host paths as
// written and as they resolve, so a symlinked home cannot hide its daemon
// directories. A source that does not exist is refused on macOS: -v would
// create it as root, and a link planted there later cannot be rechecked at
// mount time.
func (c *collector) resolved(src, field string) {
	host := c.hostPaths()
	target, err := c.resolve(src)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || host.isDarwin() {
			c.add(ReasonMount, field)
		}
		return
	}
	hosts := []HostPaths{host}
	if host.isDarwin() {
		hosts = append(hosts, c.resolvedHost(host))
	}
	switch {
	case slices.ContainsFunc(hosts, func(h HostPaths) bool { return exposesDaemonOn(target, h) }):
		c.add(ReasonDockerSocket, field)
	case slices.ContainsFunc(hosts, func(h HostPaths) bool { return systemPath(target, h) }):
		c.add(ReasonSystemPath, field)
	}
}

func (c *collector) resolvedHost(host HostPaths) HostPaths {
	for _, p := range []*string{&host.Home, &host.RuntimeDir, &host.TmpDir} {
		if !path.IsAbs(*p) {
			continue
		}
		if target, err := c.resolve(*p); err == nil {
			*p = target
		}
	}
	return host
}

// exposesDaemon reports whether a bind source is a daemon socket, a directory holding one, or /.
func (c *collector) exposesDaemon(src string) bool { return exposesDaemonOn(src, c.hostPaths()) }

func exposesDaemonOn(src string, h HostPaths) bool {
	p := h.fold(strings.ReplaceAll(strings.TrimSpace(src), `\`, "/"))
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
	}) || exposesUserDaemon(p, h)
}

func pathsOverlap(a, b string) bool {
	return pathWithin(a, b) || pathWithin(b, a)
}

func pathWithin(p, root string) bool {
	return root == "/" || p == root || strings.HasPrefix(p, root+"/")
}

func exposesUserDaemon(p string, h HostPaths) bool {
	if isHomeRoot(p) || hasDaemonDirectory(p) {
		return true
	}
	xdg := absoluteHostPath(h.RuntimeDir, h)
	if xdg != "" && pathsOverlap(p, xdg) {
		return true
	}
	// TMPDIR comes from the caller, so /tmp/podman is refused whatever it says.
	for _, base := range []string{podmanTempBase(h), "/tmp"} {
		if pathsOverlap(p, path.Join(base, "podman")) {
			return true
		}
	}
	return overlapsHomeDaemon(p, absoluteHostPath(h.Home, h)) || overlapsOtherUserDaemon(p)
}

func podmanTempBase(h HostPaths) string {
	if tmp := absoluteHostPath(h.TmpDir, h); tmp != "" {
		return tmp
	}
	return "/tmp"
}

func overlapsHomeDaemon(p, home string) bool {
	if home == "" {
		return false
	}
	if pathWithin(home, p) {
		return true
	}
	for _, dir := range []string{dockerDesktop, dockerDesktopGroup, podmanHome} {
		if pathsOverlap(p, path.Join(home, dir)) {
			return true
		}
	}
	return false
}

func overlapsOtherUserDaemon(p string) bool {
	parent, rest, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	if parent != "users" && parent != "home" {
		return false
	}
	user, _, _ := strings.Cut(rest, "/")
	return user != "" && overlapsHomeDaemon(p, "/"+parent+"/"+user)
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

func absoluteHostPath(p string, h HostPaths) string {
	if !path.IsAbs(p) && !filepath.IsAbs(p) {
		return ""
	}
	return canonicalHostPath(h.fold(strings.ReplaceAll(p, `\`, "/")))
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
