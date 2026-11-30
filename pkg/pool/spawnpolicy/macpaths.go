package spawnpolicy

import (
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
)

const darwin = "darwin"

// hostOS is the OS the policy assumes when Settings.Host is nil. Tests pin it.
var hostOS = runtime.GOOS

// HostEnv is the machine the bind sources are resolved on. A Settings.Host
// replaces the process values in full, so an empty field means unset.
type HostEnv struct {
	OS            string
	Home          string
	XDGRuntimeDir string
	TmpDir        string
}

func processHost() HostEnv {
	home, _ := os.UserHomeDir()
	return HostEnv{
		OS:            hostOS,
		Home:          home,
		XDGRuntimeDir: os.Getenv("XDG_RUNTIME_DIR"),
		TmpDir:        os.Getenv("TMPDIR"),
	}
}

func (h HostEnv) isDarwin() bool { return strings.EqualFold(h.OS, darwin) }

// macRoots are refused with everything under them. /Volumes holds the link
// from "Macintosh HD" to /, and /.vol opens a file by inode.
var macRoots = [...]string{"/system", "/library", "/volumes", "/.vol"}

// systemPath reports whether a bind source is a macOS system location. The
// match is on lower-cased text with /private dropped, so /var and /private/var,
// and any case spelling on a case-insensitive volume, are the same path.
func systemPath(src string, h HostEnv) bool {
	p := absoluteHostPath(src)
	if p == "" || !h.isDarwin() {
		return false
	}
	switch {
	case slices.ContainsFunc(macRoots[:], func(root string) bool { return pathWithin(p, root) }):
		return true
	case pathWithin(p, "/var"):
		return !macScratch(p)
	}
	return userLibrary(p, h)
}

// macScratch is the part of /var meant for work files: /var/tmp and the
// per-user temp directory /var/folders/<a>/<b>/T. Caches and the rest of
// /var/folders stay refused.
func macScratch(p string) bool {
	if pathWithin(p, "/var/tmp") {
		return true
	}
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	return len(segments) > 4 && segments[1] == "folders" && segments[4] == "t"
}

// userLibrary matches Library in every home and in the configured one.
func userLibrary(p string, h HostEnv) bool {
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(segments) >= 3 && segments[0] == "users" && segments[2] == "library" {
		return true
	}
	home := absoluteHostPath(h.Home)
	return home != "" && pathWithin(p, path.Join(home, "library"))
}
