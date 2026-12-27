package spawnpolicy

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tmpA        = "/tmp/a"
	projectPath = "/home/u/project"
	userDaemon  = "/home/u/.docker/run"
	xdgEnv      = "XDG_RUNTIME_DIR"
	tmpDirEnv   = "TMPDIR"
	testHome    = "/home/tester"
)

func bind(src string) Settings {
	return Settings{Mounts: []Mount{{Type: typeBind, Source: src, Target: "/x"}}}
}

var exposedSources = []string{
	sockPath,
	"/run/docker.sock",
	"/var/run/../run/docker.sock",
	"//var//run//docker.sock",
	"/var/run/docker.sock/",
	"/var/./run/docker.sock",
	"/VAR/RUN/DOCKER.SOCK",
	`\var\run\docker.sock`,
	"/proc/self/root/var/run/docker.sock",
	"/proc/1/root/run/docker.sock",
	"/proc/self/root/proc/self/root/run/docker.sock",
	"/proc/1/root",
	"/proc/1/cwd",
	"/run/lock",
	"/run/user/1000/bus",
	"/run/user/1000/systemd/private",
	"/run/libvirt/libvirt-sock",
	"/var/lib/app",
	"/var/lib/kubelet",
	"/private",
	"/private/etc",
	"/proc/self/cwd",
	"/proc/1/root/..",
	"/var/lib",
	"/run/systemd/private",
	"/run/dbus/system_bus_socket",
	"/run/k3s/containerd",
	"/var/snap/docker/common/run",
	"/dev",
	"/sys/fs/cgroup",
	"/etc",
	"/root",
	"/boot",
	"/private/var/run/docker.sock",
	"unix:///var/run/docker.sock",
	"file:///var/run/docker.sock",
	"/var/run",
	"/var/run/",
	"/run",
	"/",
	"/var",
	"//",
	"/..",
	"/var/lib/docker",
	"/var/lib/docker/overlay2",
	"/var/lib/containerd",
	"/run/docker",
	"/run/docker/plugins",
	"/run/containerd",
	"/run/containerd/containerd.sock",
	"/run/podman/podman.sock",
	"/run/podman",
	"/run/crio/crio.sock",
	"/run/user",
	"/run/user/1000",
	"/run/user/1000/docker.sock",
	"/run/user/1000/podman/podman.sock",
	"/run/user/1000/docker",
	"/home/u/.docker/run/docker.sock",
	"/Users/u/.docker/desktop/docker.sock",
	userDaemon,
	"/home/u/.colima",
	"/Users/me/.orbstack/run",
	"/home/u/.rd",
	"/home/u/.lima/default/sock",
	"/home/u",
	"/home",
	"/Users/me",
	"/Users",
	"/tmp/anything.sock",
	"/tmp/x.socket",
	"docker.sock",
	"../../var/run/docker.sock",
	`//./pipe/docker_engine`,
	`npipe:////./pipe/docker_engine`,
	`\\.\pipe\docker_engine`,
	`\\?\pipe\docker_engine`,
}

var safeSources = []string{
	projectPath,
	"/tmp/cache",
	"/var/log",
	"/var/libraries",
	"/runner/work",
	"/srv/docker-compose",
	"/home/u/rundocker",
	"/opt/run/docker",
	"/privatefoo/x",
}

func TestExposesDaemon(t *testing.T) {
	t.Parallel()
	for _, src := range exposedSources {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			assert.True(t, (&collector{}).exposesDaemon(src))
			var ref *Refusal
			require.ErrorAs(t, Check(bind(src)), &ref)
			assert.Equal(t, ReasonDockerSocket, ref.Reason)
			assert.Equal(t, fieldMount0, ref.Field)
		})
	}
	for _, src := range safeSources {
		t.Run("safe "+src, func(t *testing.T) {
			t.Parallel()
			assert.False(t, (&collector{}).exposesDaemon(src))
			require.NoError(t, Check(bind(src)))
		})
	}
}

func TestDaemonPathAncestors(t *testing.T) {
	t.Parallel()
	for _, root := range daemonPaths {
		t.Run(root, func(t *testing.T) {
			t.Parallel()
			for p := path.Dir(root); ; p = path.Dir(p) {
				assert.True(t, (&collector{}).exposesDaemon(p), "ancestor %q of %q", p, root)
				if p == "/" {
					break
				}
			}
		})
	}
}

func TestUserDaemonWithResolver(t *testing.T) {
	t.Parallel()
	s := bind(userDaemon)
	s.ResolvePath = func(string) (string, error) { return projectPath, nil }
	alias := bind(linkPath)
	alias.ResolvePath = func(string) (string, error) { return userDaemon, nil }
	runCases(t, []checkCase{
		{name: "direct daemon directory", s: s, reason: ReasonDockerSocket, field: fieldMount0},
		{
			name:   "resolved daemon directory",
			s:      alias,
			reason: ReasonDockerSocket,
			field:  fieldMount0,
		},
	})
}

func TestDaemonEnvironment(t *testing.T) {
	const xdgPath = "/tmp/xdg-test"
	t.Setenv(xdgEnv, xdgPath)
	setTestHome(t, testHome)
	assertDeniedDaemonSources(
		t,
		[]string{xdgPath, xdgPath + "/docker.sock-dir", "/tmp", testHome, "/home", "/", "/var"},
	)
	require.NoError(t, Check(bind(xdgPath+"-other")))
}

func TestHomeDaemonAncestors(t *testing.T) {
	const home = "/srv/accounts/tester"
	setTestHome(t, home)
	t.Setenv(xdgEnv, "relative/runtime")
	assertDeniedDaemonSources(t, []string{home, "/srv/accounts", "/srv"})
	require.NoError(t, Check(bind(home+"/project")))
	require.NoError(t, Check(bind("/relative/runtime")))
}

func TestUnrelatedDaemonPaths(t *testing.T) {
	t.Setenv(xdgEnv, "")
	setTestHome(t, testHome)
	for _, src := range []string{projectPath, "/srv/work/repo", "/tmp/x"} {
		t.Run(src, func(t *testing.T) {
			require.NoError(t, Check(bind(src)))
		})
	}
}

func TestHomeDaemonDirectories(t *testing.T) {
	const (
		home    = "/srv/accounts/operator"
		library = home + "/Library"
		desktop = library + "/Containers/com.docker.docker"
		group   = library + "/Group Containers/group.com.docker"
		local   = home + "/.local"
		podman  = local + "/share/containers"
	)
	setTestHome(t, home)
	t.Setenv(xdgEnv, "")
	t.Setenv(tmpDirEnv, "")
	assertDeniedDaemonSources(t, []string{
		desktop, desktop + "/Data", library, library + "/Containers",
		group, group + "/run", library + "/Group Containers",
		podman, podman + "/podman", local, local + "/share",
		`\PRIVATE\srv\accounts\operator\LiBrArY\CoNtAiNeRs\COM.DOCKER.DOCKER\Data`,
	})
	assertAllowedDaemonSources(t, []string{
		library + "/Preferences", library + "/Containers/com.other.app",
		library + "/Group Containers/group.other.app", local + "/share/other", home + "/project",
	})
}

func TestOtherUserDaemonDirectories(t *testing.T) {
	setTestHome(t, testHome)
	t.Setenv(xdgEnv, "")
	t.Setenv(tmpDirEnv, "")
	for _, home := range []string{"/Users/u", "/home/u"} {
		t.Run(home, func(t *testing.T) {
			library := home + "/Library"
			local := home + "/.local"
			assertDeniedDaemonSources(t, []string{library, local})
			for _, dir := range []string{
				library + "/Containers/com.docker.docker",
				library + "/Group Containers/group.com.docker",
				local + "/share/containers",
			} {
				assertDeniedDaemonSources(t, []string{dir, dir + "/data", path.Dir(dir)})
			}
			assertAllowedDaemonSources(t, []string{
				library + "/Containers/com.other.app", library + "/Preferences",
				local + "/share/other", home + "/work",
			})
		})
	}
}

func TestTmpPodmanDaemonDirectory(t *testing.T) {
	setTestHome(t, testHome)
	t.Setenv(xdgEnv, "")
	const tmp = "/tmp/unique/work"
	t.Setenv(tmpDirEnv, "/private"+tmp)
	assertDeniedDaemonSources(
		t,
		[]string{tmp + "/podman", tmp + "/PODMAN/machine", tmp, "/tmp/unique", "/tmp"},
	)
	assertAllowedDaemonSources(t, []string{tmp + "/repo", tmp + "/podman-other"})

	const folders = "/var/folders"
	const machineTmp = folders + "/x/machine/T"
	t.Setenv(tmpDirEnv, "/private"+machineTmp)
	assertDeniedDaemonSources(t, []string{
		machineTmp, path.Dir(machineTmp), folders + "/x", folders, "/private" + folders,
	})
	assertAllowedDaemonSources(t, []string{folders + "/y/T/work", machineTmp + "/work"})

	t.Setenv(tmpDirEnv, "relative/tmp")
	require.NoError(t, Check(bind("/relative/tmp/podman")))
}

func TestDefaultPodmanDaemonDirectory(t *testing.T) {
	const (
		tmp    = "/tmp"
		podman = tmp + "/podman"
	)
	t.Setenv(xdgEnv, "")
	for _, tc := range []struct {
		name   string
		tmpDir string
		unset  bool
	}{
		{name: "empty", tmpDir: ""},
		{name: "unset", unset: true},
		{name: "relative", tmpDir: "relative/tmp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tmpDirEnv, tc.tmpDir)
			if tc.unset {
				require.NoError(t, os.Unsetenv(tmpDirEnv))
			}
			assertDeniedDaemonSources(t, []string{podman, podman + "/x", tmp})
			assertAllowedDaemonSources(
				t,
				[]string{tmp + "/ws", tmp + "/x", "/var/folders/x/T/work"},
			)
		})
	}
}

func assertAllowedDaemonSources(t *testing.T, sources []string) {
	t.Helper()
	for _, src := range sources {
		t.Run(src, func(t *testing.T) {
			require.NoError(t, Check(bind(src)))
		})
	}
}

func assertDeniedDaemonSources(t *testing.T, sources []string) {
	t.Helper()
	for _, src := range sources {
		t.Run(src, func(t *testing.T) {
			var ref *Refusal
			require.ErrorAs(t, Check(bind(src)), &ref)
			assert.Equal(t, ReasonDockerSocket, ref.Reason)
			assert.Equal(t, fieldMount0, ref.Field)
		})
	}
}

func setTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

var mountFieldCases = []checkCase{
	{
		name:   "quote in target",
		s:      Settings{Mounts: []Mount{{Type: typeBind, Source: tmpA, Target: "/x\"y"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "carriage return in target",
		s:      Settings{Mounts: []Mount{{Type: typeBind, Source: tmpA, Target: "/x\r"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "NUL in target",
		s:      Settings{Mounts: []Mount{{Type: typeBind, Source: tmpA, Target: "/x\x00"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name: "comma in target adds an option",
		s: Settings{
			Mounts: []Mount{{Type: typeBind, Source: tmpA, Target: "/x,source=/run/x"}},
		},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name: "comma in source adds an option",
		s: Settings{
			Mounts: []Mount{{Type: typeBind, Source: "/tmp/a,source=/run/x", Target: "/x"}},
		},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "quote in type",
		s:      Settings{Mounts: []Mount{{Type: `bind"`, Source: tmpA, Target: "/x"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name: "newline in other",
		s: Settings{
			Mounts: []Mount{{Type: typeBind, Source: tmpA, Other: []string{"ro\n"}}},
		},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "relative bind source",
		s:      Settings{Mounts: []Mount{{Type: typeBind, Source: "./link", Target: "/x"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "dot bind source",
		s:      Settings{Mounts: []Mount{{Type: typeBind, Source: ".", Target: "/x"}}},
		reason: ReasonDockerSocket,
		field:  fieldMount0,
	},
	{
		name: "volume mount",
		s:    Settings{Mounts: []Mount{{Type: typeVolume, Source: "cache", Target: "/c"}}},
	},
	{
		name: "tmpfs mount",
		s: Settings{
			Mounts: []Mount{{Type: "tmpfs", Target: "/t", Other: []string{"tmpfs-size=1m"}}},
		},
	},
	{
		name: "readonly other",
		s: Settings{
			Mounts: []Mount{
				{
					Type:   typeBind,
					Source: "/home/u/p",
					Target: "/p",
					Other:  []string{"readonly", "consistency=cached"},
				},
			},
		},
	},
	{
		name: "no type", s: Settings{Mounts: []Mount{{Source: sockPath, Target: "/x"}}},
		reason: ReasonDockerSocket, field: fieldMount0,
	},
	{name: "second entry", s: Settings{Mounts: []Mount{
		{Type: typeVolume, Source: "a", Target: "/a"},
		{Type: typeBind, Source: "/run/docker.sock", Target: "/b"},
	}}, reason: ReasonDockerSocket, field: "mounts[1]"},
	{name: "source in other", s: Settings{Mounts: []Mount{{
		Type: typeBind, Target: "/x",
		Other: []string{"source=/var/run/docker.sock"},
	}}}, reason: ReasonDockerSocket, field: fieldMount0},
	{
		name:   "src in other",
		s:      Settings{Mounts: []Mount{{Other: []string{"SRC=/run/docker.sock"}}}},
		reason: ReasonDockerSocket,
		field:  fieldMount0,
	},
	{
		name: "volume-opt bind of socket", s: Settings{Mounts: []Mount{{
			Type: typeVolume, Source: "v", Target: "/x",
			Other: []string{"volume-opt=device=/var/run/docker.sock", "volume-opt=o=bind"},
		}}},
		reason: ReasonMount, field: fieldMount0,
	},
	{name: "volume driver", s: Settings{Mounts: []Mount{{
		Type: typeVolume, Source: "v", Target: "/x",
		Other: []string{"volume-driver=local"},
	}}}, reason: ReasonMount, field: fieldMount0},
	{name: "bind propagation", s: Settings{Mounts: []Mount{{
		Type: typeBind, Source: "/p", Target: "/x",
		Other: []string{"bind-propagation=rshared"},
	}}}, reason: ReasonMount, field: fieldMount0},
	{
		name:   "npipe type",
		s:      Settings{Mounts: []Mount{{Type: "npipe", Source: "x", Target: "/x"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "unknown type",
		s:      Settings{Mounts: []Mount{{Type: "image", Source: "x", Target: "/x"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name: "env variable source",
		s: Settings{
			Mounts: []Mount{{Type: typeBind, Source: "${localEnv:SOCK}", Target: "/x"}},
		},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "home tilde source",
		s:      Settings{Mounts: []Mount{{Type: typeBind, Source: "~/.docker", Target: "/x"}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
	{
		name:   "empty stray token",
		s:      Settings{Mounts: []Mount{{Type: typeVolume, Source: "v", Other: []string{""}}}},
		reason: ReasonMount,
		field:  fieldMount0,
	},
}

func TestMountStructFields(t *testing.T) {
	t.Parallel()
	runCases(t, mountFieldCases)
}

func wsMount(v string) Settings { return Settings{WorkspaceMount: v} }

var workspaceCases = []checkCase{
	{
		name:   "relative source",
		s:      wsMount("type=bind,source=./p,target=/x"),
		reason: ReasonMount,
		field:  fieldWorkspace,
	},
	{
		name:   "NUL in source",
		s:      wsMount("type=bind,source=/var/run/docker.sock\x00,target=/x"),
		reason: ReasonMount,
		field:  fieldWorkspace,
	},
	{
		name: "mount flag relative source",
		s: Settings{
			RunArgs: []string{"--mount=type=bind,source=./p,target=/x"},
		},
		reason: ReasonMount,
		field:  fieldArg0,
	},
	{
		name: "default style",
		s:    wsMount("source=/home/u/p,target=/workspaces/p,type=bind,consistency=cached"),
	},
	{name: "empty suppresses", s: wsMount("")},
	{
		name: "socket", s: wsMount("type=bind,source=/var/run/docker.sock,target=/x"),
		reason: ReasonDockerSocket, field: fieldWorkspace,
	},
	{
		name:   "src dst",
		s:      wsMount("type=bind,src=/run/docker.sock,dst=/x"),
		reason: ReasonDockerSocket,
		field:  fieldWorkspace,
	},
	{
		name: "upper keys", s: wsMount("TYPE=bind,SOURCE=/run/docker.sock,TARGET=/x"),
		reason: ReasonDockerSocket, field: fieldWorkspace,
	},
	{
		name: "quoted field", s: wsMount(`type=bind,"source=/var/run/docker.sock",target=/x`),
		reason: ReasonDockerSocket, field: fieldWorkspace,
	},
	{
		name:   "duplicate source",
		s:      wsMount("type=bind,source=/home/u/p,source=/var/run/docker.sock,target=/x"),
		reason: ReasonDockerSocket,
		field:  fieldWorkspace,
	},
	{
		name: "spaced value", s: wsMount("type=bind,source= /var/run/docker.sock ,target=/x"),
		reason: ReasonMount, field: fieldWorkspace,
	},
	{
		name:   "mount flag trailing source space",
		s:      volArgs(argMount, "source=/tmp/link "),
		reason: ReasonMount,
		field:  fieldArg0,
	},
	{
		name:   "mount flag source tab",
		s:      volArgs(argMount, "src=\t/x"),
		reason: ReasonMount,
		field:  fieldArg0,
	},
	{
		name:   "root",
		s:      wsMount("type=bind,source=/,target=/host"),
		reason: ReasonDockerSocket,
		field:  fieldWorkspace,
	},
	{
		name: "newline", s: wsMount("type=bind,source=/p,target=/x\nsource=/run/docker.sock"),
		reason: ReasonMount, field: fieldWorkspace,
	},
	{
		name:   "bare quote",
		s:      wsMount(`type=bind,source=/p"x,target=/x`),
		reason: ReasonMount,
		field:  fieldWorkspace,
	},
	{
		name: "unknown key", s: wsMount("type=bind,source=/p,target=/x,bind-propagation=rshared"),
		reason: ReasonMount, field: fieldWorkspace,
	},
	{
		name: "mount flag split",
		s: Settings{
			RunArgs: []string{argMount, "type=bind,source=/var/run/docker.sock,target=/x"},
		},
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name: "mount flag equals",
		s: Settings{
			RunArgs: []string{"--mount=type=bind,source=/var/run/docker.sock,target=/x"},
		},
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name: "mount flag readonly",
		s: Settings{
			RunArgs: []string{"--mount=type=bind,source=/run/docker.sock,target=/x,readonly"},
		},
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name: "mount flag volume-opt",
		s: Settings{
			RunArgs: []string{
				"--mount=type=volume,volume-opt=device=/run/docker.sock,target=/x",
			},
		},
		reason: ReasonMount,
		field:  fieldArg0,
	},
}

func TestWorkspaceMountAndMountFlag(t *testing.T) {
	t.Parallel()
	runCases(t, workspaceCases)
}

const sockVolume = "/var/run/docker.sock:/var/run/docker.sock"

func volArgs(a ...string) Settings { return Settings{RunArgs: a} }

var volumeCases = []checkCase{
	{name: "NUL in source", s: volArgs("-v", "/p\x00:/x"), reason: ReasonMount, field: fieldArg0},
	{name: "relative path", s: volArgs("-v", "./d:/x"), reason: ReasonMount, field: fieldArg0},
	{name: "dot only", s: volArgs("--volume=.:/x"), reason: ReasonDockerSocket, field: fieldArg0},
	{
		name:   "short split",
		s:      volArgs("-v", sockVolume),
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name:   "short split ro",
		s:      volArgs("-v", sockVolume+":ro"),
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name:   "short attached",
		s:      volArgs("-v" + sockVolume),
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name:   "short equals",
		s:      volArgs("-v=/var/run:/x"),
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name:   "short equals only",
		s:      volArgs("-v=", argPrivileged),
		reason: ReasonPrivileged,
		field:  "runArgs[1]",
	},
	{
		name:   "long equals",
		s:      volArgs("--volume=/run/docker.sock:/x"),
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name:   "long split",
		s:      volArgs("--volume", sockVolume),
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{name: "host root", s: volArgs("-v", "/:/host"), reason: ReasonDockerSocket, field: fieldArg0},
	{
		name:   "var run dir",
		s:      volArgs("-v", "/var/run:/var/run"),
		reason: ReasonDockerSocket,
		field:  fieldArg0,
	},
	{
		name:   "spaced element",
		s:      volArgs("-v /var/run/docker.sock:/x"),
		reason: ReasonMount,
		field:  fieldArg0,
	},
	{
		name:   "internal source control",
		s:      volArgs("-v", "/tmp/li\u0085nk:/host"),
		reason: ReasonMount,
		field:  fieldArg0,
	},
	{
		name:   "unresolved variable",
		s:      volArgs("-v", "${SOCK}:/x"),
		reason: ReasonMount,
		field:  fieldArg0,
	},
	{name: "missing value", s: volArgs("-v"), reason: ReasonMount, field: fieldArg0},
	{name: "flag as value", s: volArgs("-v", argPrivileged), reason: ReasonMount, field: fieldArg0},
	{
		name:   "second -v",
		s:      volArgs("-v", "a:/a", "-v", sockVolume),
		reason: ReasonDockerSocket,
		field:  "runArgs[2]",
	},
}

func TestVolumeFlag(t *testing.T) {
	t.Parallel()
	runCases(t, volumeCases)
}

func TestVolumeOptions(t *testing.T) {
	t.Parallel()
	const (
		spec    = projectPath + ":/work:"
		rshared = "rshared"
	)
	denied := []struct {
		name    string
		options string
	}{
		{"recursive shared", rshared},
		{"recursive slave", "rslave"},
		{"shared propagation", "shared"},
		{"slave propagation", "slave"},
		{"mixed propagation", "ro," + rshared},
		{"trailing comma", "ro,"},
		{"empty options", ""},
		{"unknown option", "bogus"},
		{"wrong case", "RO"},
		{"four parts", "ro:extra"},
	}
	cases := []checkCase{{
		name:   "long flag propagation",
		s:      volArgs("--volume=" + spec + rshared),
		reason: ReasonMount,
		field:  fieldArg0,
	}}
	for _, row := range denied {
		cases = append(cases, checkCase{
			name:   row.name,
			s:      volArgs("-v", spec+row.options),
			reason: ReasonMount,
			field:  fieldArg0,
		})
	}
	for _, opt := range []string{"ro", "rw,z", "Z", "rprivate,nocopy", "cached", "delegated", "consistent", "private"} {
		cases = append(cases, checkCase{name: "allowed " + opt, s: volArgs("-v", spec+opt)})
	}
	runCases(t, cases)
}

func TestVolumeFlagPreservesRawSource(t *testing.T) {
	t.Parallel()
	const source = "/tmp/link"
	s := volArgs("-v", source+" :/host")
	s.ResolvePath = func(p string) (string, error) {
		if p == source {
			return "/run", nil
		}
		return "", fs.ErrNotExist
	}
	runCases(t, []checkCase{{
		name: "trailing source space", s: s, reason: ReasonMount, field: fieldArg0,
	}})
}

func TestBindParentSegments(t *testing.T) {
	t.Parallel()
	const src = "/tmp/p/link/../alias"
	s := volArgs("-v", src+":/host")
	s.ResolvePath = func(p string) (string, error) {
		if p == src {
			return "/tmp/alias", nil
		}
		return "", fs.ErrNotExist
	}
	runCases(t, []checkCase{
		{name: "symlink before parent", s: s, reason: ReasonMount, field: fieldArg0},
		{
			name:   "backslash parent",
			s:      bind(`/tmp\p\..\alias`),
			reason: ReasonMount,
			field:  fieldMount0,
		},
		{
			name:   "nested parents",
			s:      bind("/home/u/../.."),
			reason: ReasonDockerSocket,
			field:  fieldMount0,
		},
		{name: "run parent", s: bind("/run/.."), reason: ReasonDockerSocket, field: fieldMount0},
		{
			name:   "leading root parent",
			s:      bind("/.."),
			reason: ReasonDockerSocket,
			field:  fieldMount0,
		},
		{name: "dot-dot within segment", s: bind("/home/u/project..old")},
	})
}

func TestResolvePath(t *testing.T) {
	t.Parallel()
	resolver := func(m map[string]string, err error) func(string) (string, error) {
		return func(p string) (string, error) {
			if r, ok := m[p]; ok {
				return r, nil
			}
			return "", err
		}
	}
	link := map[string]string{linkPath: sockPath, "/home/u/dir": "/home/u/real"}
	cases := []struct {
		name   string
		src    string
		res    func(string) (string, error)
		reason Reason
	}{
		{"symlink to socket", linkPath, resolver(link, fs.ErrNotExist), ReasonDockerSocket},
		{"symlink to directory", "/home/u/dir", resolver(link, fs.ErrNotExist), ""},
		{"missing path", "/home/u/new", resolver(link, fs.ErrNotExist), ReasonMount},
		{
			"unreadable path",
			"/home/u/secret",
			resolver(link, errors.New("permission denied")),
			ReasonMount,
		},
		{"no resolver", linkPath, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := bind(tc.src)
			s.ResolvePath = tc.res
			err := Check(s)
			if tc.reason == "" {
				require.NoError(t, err)
				return
			}
			var ref *Refusal
			require.ErrorAs(t, err, &ref)
			assert.Equal(t, tc.reason, ref.Reason)
		})
	}
}
