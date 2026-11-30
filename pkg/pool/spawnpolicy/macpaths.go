package spawnpolicy

import (
	"os"
	"path"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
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

// isDarwin falls back to the process OS when the field is empty, and treats
// any name other than linux or windows as macOS, so a misspelled Host.OS
// cannot switch the macOS rules off.
func (h HostEnv) isDarwin() bool {
	switch strings.ToLower(strings.TrimSpace(h.OS)) {
	case "":
		return hostOS == darwin
	case "linux", "windows":
		return false
	}
	return true
}

// fold lower-cases a path. APFS also folds characters such as the long s and
// the st ligature onto ASCII letters, so on macOS the full Unicode fold is
// used, between two decompositions as canonical caseless matching requires.
func (h HostEnv) fold(p string) string {
	if h.isDarwin() {
		return norm.NFD.String(cases.Fold().String(norm.NFD.String(p)))
	}
	return strings.ToLower(p)
}

// macRoots are refused with everything under them. /Volumes holds the link
// from "Macintosh HD" to /, /.vol opens a file by inode, and /cores holds
// core dumps.
var macRoots = [...]string{"/system", "/library", "/volumes", "/.vol", "/cores", "/applications"}

// systemPath reports whether a bind source is a macOS system location. The
// match is on lower-cased text with /private dropped, so /var and /private/var,
// and any case spelling on a case-insensitive volume, are the same path.
func systemPath(src string, h HostEnv) bool {
	p := absoluteHostPath(src, h)
	if p == "" || !h.isDarwin() {
		return false
	}
	switch {
	case slices.ContainsFunc(macRoots[:], func(root string) bool { return pathWithin(p, root) }):
		return true
	case launchdPath(p):
		return true
	case pathWithin(p, "/var"):
		return !macScratch(p)
	}
	return userLibrary(p, h)
}

// launchdPath matches the per-login directories that hold the ssh-agent
// socket, which has no .sock suffix.
func launchdPath(p string) bool {
	return slices.ContainsFunc(strings.Split(p, "/"), func(segment string) bool {
		return strings.HasPrefix(segment, "com.apple.launchd.")
	})
}

// macScratch is the part of /var meant for work files: /var/tmp and the
// per-user temp directory /var/folders/<a>/<b>/T. Caches and the rest of
// /var/folders stay refused.
func macScratch(p string) bool {
	if pathWithin(p, "/var/tmp") {
		return true
	}
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(segments) < 5 || segments[1] != "folders" || segments[4] != "t" {
		return false
	}
	return len(segments) < 6 || segments[5] != "podman"
}

// userLibrary matches Library in every home and in the configured one.
func userLibrary(p string, h HostEnv) bool {
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(segments) >= 3 && segments[0] == "users" && segments[2] == "library" {
		return true
	}
	home := absoluteHostPath(h.Home, h)
	return home != "" && pathWithin(p, path.Join(home, "library"))
}
