package spawnpolicy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	macHome   = "/Users/pool"
	macTmpDir = "/var/folders/zz/pooltemp/T"
	macReal   = "/Users/pool/work/real"
	linux     = "linux"
)

func darwinHost() *HostEnv {
	return &HostEnv{OS: darwin, Home: macHome, TmpDir: macTmpDir}
}

func linuxHost() *HostEnv {
	return &HostEnv{OS: linux, Home: "/home/pool"}
}

func onHost(src string, h *HostEnv, resolve func(string) (string, error)) Settings {
	s := bind(src)
	s.Host, s.ResolvePath = h, resolve
	return s
}

func resolveTo(m map[string]string) func(string) (string, error) {
	return func(p string) (string, error) {
		if target, ok := m[p]; ok {
			return target, nil
		}
		return "", fs.ErrNotExist
	}
}

func hostCases(h *HostEnv, reason Reason, sources ...string) []checkCase {
	cases := make([]checkCase, 0, len(sources))
	for _, src := range sources {
		cases = append(cases, checkCase{
			name: src, s: onHost(src, h, nil), reason: reason, field: fieldMount0,
		})
	}
	return cases
}

func TestMacSystemPathsAreRefused(t *testing.T) {
	t.Parallel()
	runCases(t, hostCases(
		darwinHost(),
		ReasonSystemPath,
		"/var/root",
		"/private/var/root",
		"/var/root/.ssh",
		"/Var/Root",
		"/var/db",
		"/private/var/db",
		"/private/var/db/dslocal",
		"/PRIVATE/VAR/DB",
		"/var/log",
		"/private/var/log",
		"/private/var/log/system.log",
		"/var/folders/ab",
		"/var/folders/ab/cdef",
		"/var/folders/ab/cdef/C",
		"/private/var/folders/ab/cdef/0/x",
		"/System",
		"/system/library",
		"/System/Volumes/Data/Users/x",
		"/Library",
		"/LIBRARY/Keychains",
		"/Volumes",
		"/Volumes/Macintosh HD",
		"/.vol/16777220/2",
		"/Users/other/Library/Keychains",
		"/Users/OTHER/LIBRARY/Keychains",
		macHome+"/Library/Application Support",
	))
}

func TestMacRefusalCoversTheHomeAndTheDaemonPaths(t *testing.T) {
	t.Parallel()
	runCases(t, hostCases(darwinHost(), ReasonDockerSocket,
		"/var", "/private/var", "/var/folders", "/private/var/folders",
		"/Users/other/Library", macHome+"/Library",
	))
	moved := &HostEnv{OS: darwin, Home: "/Volumes/data/pool"}
	runCases(t, hostCases(moved, ReasonSystemPath, "/Volumes/data/pool/Library/Caches"))
}

func TestMacScratchAndWorkspacePathsPass(t *testing.T) {
	t.Parallel()
	runCases(t, hostCases(
		darwinHost(),
		"",
		macHome+"/work/repo",
		macHome+"/Documents/x",
		macHome+"/Libraryx",
		"/var/tmp",
		"/var/tmp/ws",
		"/private/var/tmp/ws",
		"/tmp/ws",
		"/private/tmp/ws",
		"/var/folders/ab/cdef/T/ws",
		"/private/var/folders/ab/cdef/t/ws",
		macTmpDir+"/work",
		"/opt/work",
		"/Applications/Tool",
		"/Volumesfoo/x",
		"/Systemx",
		"/Library2",
	))
}

func TestLinuxIsUnchanged(t *testing.T) {
	t.Parallel()
	sources := []string{
		"/var/root", "/private/var/db", "/var/log", "/var/www", "/var/folders/ab/cdef/C",
		"/System", "/Library", "/Volumes/x", "/.vol/1", "/Users/other/Library/Keychains",
		"/home/pool/Library/Preferences", "/srv", "/opt/work", "/tmp/x", "/home/pool/work",
	}
	for _, host := range []*HostEnv{linuxHost(), nil} {
		runCases(t, hostCases(host, "", sources...))
	}
}

func TestMacRefusalsKeepTheirReasonCodes(t *testing.T) {
	t.Parallel()
	require.Equal(t, Reason("system_path"), ReasonSystemPath)
	err := Check(onHost("/var/root/secret-name", darwinHost(), nil))
	var ref *Refusal
	require.ErrorAs(t, err, &ref)
	require.NotContains(t, err.Error(), "secret-name")
	require.Equal(t, fieldMount0, ref.Field)
}

func TestMacSymlinkIntoADeniedPath(t *testing.T) {
	t.Parallel()
	links := map[string]string{
		"/Users/pool/work/to-root":    "/private/var/root",
		"/Users/pool/work/to-system":  "/System/Library",
		"/tmp/to-db":                  "/private/var/db",
		"/Users/pool/work/to-etc":     "/private/etc/passwd",
		"/Users/pool/work/to-library": macHome + "/Library/Preferences",
		"/Users/pool/work/to-folders": "/private/var/folders/ab/cdef/C",
		macReal:                       macReal,
		"/Users/pool/work/to-tmp":     "/private/tmp/ws",
	}
	reasons := map[string]Reason{
		"/Users/pool/work/to-root":    ReasonSystemPath,
		"/Users/pool/work/to-system":  ReasonSystemPath,
		"/tmp/to-db":                  ReasonSystemPath,
		"/Users/pool/work/to-etc":     ReasonDockerSocket,
		"/Users/pool/work/to-library": ReasonSystemPath,
		"/Users/pool/work/to-folders": ReasonSystemPath,
		macReal:                       "",
		"/Users/pool/work/to-tmp":     "",
	}
	var cases []checkCase
	for src, reason := range reasons {
		cases = append(cases, checkCase{
			name: src, s: onHost(src, darwinHost(), resolveTo(links)),
			reason: reason, field: fieldMount0,
		})
	}
	runCases(t, cases)
}

func TestSymlinkOnDiskIntoTheHomeLibrary(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home := filepath.Join(root, "home")
	lib := filepath.Join(home, "Library", "Preferences")
	require.NoError(t, os.MkdirAll(lib, 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(home, "work"), 0o700))
	link := filepath.Join(root, "link")
	require.NoError(t, os.Symlink(lib, link))
	homeLink := filepath.Join(root, "homelink")
	require.NoError(t, os.Symlink(home, homeLink))
	host := &HostEnv{OS: darwin, Home: home}
	linked := &HostEnv{OS: darwin, Home: homeLink}

	runCases(t, []checkCase{
		{
			name:   "link",
			s:      onHost(link, host, filepath.EvalSymlinks),
			reason: ReasonSystemPath,
			field:  fieldMount0,
		},
		{
			name:   "symlinked home",
			s:      onHost(lib, linked, filepath.EvalSymlinks),
			reason: ReasonSystemPath,
			field:  fieldMount0,
		},
		{
			name:  "workspace",
			s:     onHost(filepath.Join(home, "work"), host, filepath.EvalSymlinks),
			field: fieldMount0,
		},
	})
}

func TestMissingSourceIsRefusedOnMacOnly(t *testing.T) {
	t.Parallel()
	missing := func(string) (string, error) { return "", fs.ErrNotExist }
	broken := func(string) (string, error) { return "", errors.New("permission denied") }
	runCases(t, []checkCase{
		{
			name:   "darwin missing",
			s:      onHost(macHome+"/new", darwinHost(), missing),
			reason: ReasonMount,
			field:  fieldMount0,
		},
		{
			name:   "darwin unreadable",
			s:      onHost(macHome+"/x", darwinHost(), broken),
			reason: ReasonMount,
			field:  fieldMount0,
		},
		{
			name:  "darwin no resolver",
			s:     onHost(macHome+"/new", darwinHost(), nil),
			field: fieldMount0,
		},
		{
			name:  "linux missing",
			s:     onHost("/home/pool/new", linuxHost(), missing),
			field: fieldMount0,
		},
		{
			name:   "linux unreadable",
			s:      onHost("/home/pool/x", linuxHost(), broken),
			reason: ReasonMount,
			field:  fieldMount0,
		},
	})
}

func TestHostOverridesTheProcessEnvironment(t *testing.T) {
	t.Parallel()
	const podman = "/srv/pool/.local/share/containers"
	host := &HostEnv{OS: linux, Home: "/srv/pool", XDGRuntimeDir: "/srv/xdg", TmpDir: "/srv/tmp"}
	runCases(t, []checkCase{
		{
			name:   "host home",
			s:      onHost(podman, host, nil),
			reason: ReasonDockerSocket,
			field:  fieldMount0,
		},
		{
			name:  "process home is not used",
			s:     onHost(podman, &HostEnv{OS: linux}, nil),
			field: fieldMount0,
		},
		{
			name:   "host xdg",
			s:      onHost("/srv/xdg/x", host, nil),
			reason: ReasonDockerSocket,
			field:  fieldMount0,
		},
		{
			name:   "host tmpdir",
			s:      onHost("/srv/tmp/podman/m", host, nil),
			reason: ReasonDockerSocket,
			field:  fieldMount0,
		},
		{
			name:   "tmp podman always",
			s:      onHost("/tmp/podman/m", host, nil),
			reason: ReasonDockerSocket,
			field:  fieldMount0,
		},
		{name: "tmp neighbour", s: onHost("/tmp/podman-other", host, nil), field: fieldMount0},
	})
}
