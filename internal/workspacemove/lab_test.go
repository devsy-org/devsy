//go:build linux

package workspacemove

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const labProject = "shoplab"

const labCompose = `name: shoplab
services:
  db:
    image: postgres:16-alpine
    environment:
      POSTGRES_PASSWORD: lab-secret
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres"]
      interval: 1s
      timeout: 3s
      retries: 60
  dev:
    image: mcr.microsoft.com/devcontainers/base:alpine
    command: ["sleep", "infinity"]
    init: true
    working_dir: /workspaces/shop
    environment:
      API_TOKEN: lab-token
    volumes:
      - ./src:/workspaces/shop
      - devhome:/home/vscode
    depends_on:
      - db
volumes:
  pgdata: {}
  devhome: {}
`

type lab struct {
	t       *testing.T
	root    string
	source  Host
	target  Host
	srcBind string
	dstBind string
	moves   int
	keep    bool

	sharedFirewallLost bool
}

func newLab(t *testing.T) *lab {
	t.Helper()
	source, target := os.Getenv("DEVSY_TEST_MOVE_SOURCE"), os.Getenv("DEVSY_TEST_MOVE_TARGET")
	if source == "" || target == "" {
		t.Skip("set DEVSY_TEST_MOVE_SOURCE and DEVSY_TEST_MOVE_TARGET to two Docker daemons")
	}
	root := "/tmp/movelab"
	l := &lab{
		t:       t,
		root:    root,
		source:  Host{Name: "laptop", DockerHost: source},
		target:  Host{Name: "server", DockerHost: target},
		srcBind: filepath.Join(root, "laptop", "shop", "src"),
		dstBind: filepath.Join(root, "server", "shop", "src"),
		keep:    os.Getenv("DEVSY_TEST_MOVE_KEEP_IMAGES") != "",
	}
	l.reset()
	l.seed()
	return l
}

func (l *lab) ctx() context.Context { return context.Background() }

func (l *lab) purge(host Host) {
	filter := "label=com.docker.compose.project=" + labProject
	for _, kind := range [][]string{{"ps", "-a", "-q"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
		out, _ := host.Run(l.ctx(), append(kind, "--filter", filter)...)
		if out == "" {
			continue
		}
		rm := []string{kind[0], "rm"}
		if kind[0] == "ps" {
			rm = []string{"rm", "-f", "-v"}
		}
		_, _ = host.Run(l.ctx(), append(rm, strings.Fields(out)...)...)
	}
	if images, _ := host.Run(l.ctx(), "images", "--format", "{{.Repository}}:{{.Tag}}",
		"--filter", "reference=devsy-move/*"); images != "" {
		_, _ = host.Run(l.ctx(), append([]string{"rmi", "-f"}, strings.Fields(images)...)...)
	}
}

func (l *lab) reset() {
	l.purge(l.source)
	l.purge(l.target)
	require.NoError(l.t, os.RemoveAll(l.root))
}

func (l *lab) host(dir string, name string, args ...string) string {
	l.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "DOCKER_HOST="+l.source.DockerHost)
	out, err := cmd.CombinedOutput()
	require.NoError(l.t, err, "%s %v: %s", name, args, out)
	return strings.TrimSpace(string(out))
}

func (l *lab) seed() {
	project := filepath.Dir(l.srcBind)
	require.NoError(l.t, os.MkdirAll(l.srcBind, 0o755))
	require.NoError(l.t, os.WriteFile(filepath.Join(project, "compose.yaml"), []byte(labCompose), 0o644))
	write := func(name, content string) {
		require.NoError(l.t, os.WriteFile(filepath.Join(l.srcBind, name), []byte(content), 0o644))
	}
	write("app.txt", "version 1\n")
	write(".gitignore", ".env\n")
	l.host(l.srcBind, "git", "init", "-q", "-b", "main")
	l.host(l.srcBind, "git", "add", ".")
	l.host(l.srcBind, "git", "-c", "user.name=lab", "-c", "user.email=lab@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "first")
	write("app.txt", "version 2, not committed\n")
	write("new.txt", "untracked\n")
	write(".env", "TOKEN=abc\n")

	l.host(project, "docker", "compose", "up", "-d", "--wait")
	l.exec(l.source, "db", "psql", "-U", "postgres", "-c",
		"create table orders as select g as id, md5(g::text) as note from generate_series(1,200000) g")
	l.exec(l.source, "dev", "sh", "-c", strings.Join([]string{
		"printf '#!/bin/sh\\necho labtool ok\\n' > /usr/local/bin/labtool",
		"chmod 755 /usr/local/bin/labtool",
		"echo session-7 > /home/vscode/.agent-session",
		"chown 1000:1000 /home/vscode/.agent-session",
		"ln /home/vscode/.agent-session /home/vscode/hard",
		"ln -s .agent-session /home/vscode/soft",
		"chmod 600 /home/vscode/.agent-session",
		"mkdir -p '/home/vscode/odd dir' && printf x > \"/home/vscode/odd dir/$(printf 'two\\nlines')\"",
		"mkfifo /home/vscode/pipe",
		"truncate -s 3M /home/vscode/sparse",
		"touch -d '2020-01-02 03:04:05' /home/vscode/hard",
		"rm /etc/motd && echo 'export LAB=1' >> /etc/profile && mkdir -p /opt/lab/deep && echo nested > /opt/lab/deep/file",
		"chown -R 1000:1000 /opt/lab && chmod 700 /opt/lab/deep",
		"chmod 700 /etc/apk && chown 1000:1000 /etc/apk",
	}, " && "))
	require.NoError(l.t, syscall.Setxattr(filepath.Join(l.srcBind, "app.txt"), "user.note", []byte("keep me"), 0))
	require.NoError(l.t, syscall.Setxattr(
		filepath.Join(l.volumePath(l.source, "devhome"), "hard"), "security.capability",
		[]byte{1, 0, 0, 2, 0, 32, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, 0))
}

func (l *lab) container(host Host, service string) string {
	l.t.Helper()
	id, err := host.Run(l.ctx(), "ps", "-a", "-q",
		"--filter", "label=com.docker.compose.project="+labProject,
		"--filter", "label=com.docker.compose.service="+service)
	require.NoError(l.t, err)
	require.NotEmpty(l.t, id, "no %s container on %s", service, host.Name)
	return id
}

func (l *lab) exec(host Host, service string, args ...string) string {
	l.t.Helper()
	out, err := host.Run(l.ctx(), append([]string{"exec", l.container(host, service)}, args...)...)
	require.NoError(l.t, err)
	return out
}

func (l *lab) volumePath(host Host, name string) string {
	l.t.Helper()
	out, err := host.Run(l.ctx(), "volume", "inspect", "--format", "{{.Mountpoint}}", labProject+"_"+name)
	require.NoError(l.t, err)
	return out
}

func (l *lab) bindPath(host Host) string {
	if host.Name == l.target.Name {
		return l.dstBind
	}
	return l.srcBind
}

func xattr(t *testing.T, path, name string) string {
	t.Helper()
	buf := make([]byte, 64)
	n, err := syscall.Getxattr(path, name, buf)
	require.NoError(t, err, "%s on %s", name, path)
	return string(buf[:n])
}

func (l *lab) startedAt() string {
	l.t.Helper()
	out, err := l.source.Run(l.ctx(), "inspect", "--format", "{{.State.StartedAt}}", l.container(l.source, "db"))
	require.NoError(l.t, err)
	return out
}

func (l *lab) requireWorkspace(host Host) {
	l.t.Helper()
	require.Equal(l.t, "200000|20000100000",
		l.exec(host, "db", "psql", "-U", "postgres", "-tAc", "select count(*), sum(id) from orders"))
	require.Equal(l.t, "labtool ok", l.exec(host, "dev", "labtool"))
	require.Equal(l.t, "gone export LAB=1 nested 1000 700 1000 700", l.exec(host, "dev", "sh", "-c",
		"echo $(test -e /etc/motd || echo gone) $(tail -1 /etc/profile) $(cat /opt/lab/deep/file) "+
			"$(stat -c '%u %a' /opt/lab/deep) $(stat -c '%u %a' /etc/apk)"))
	require.Equal(l.t, "M app.txt\n?? new.txt",
		l.exec(host, "dev", "git", "-c", "safe.directory=*", "-C", "/workspaces/shop", "status", "--porcelain"))
	require.Equal(l.t, "version 2, not committed", l.exec(host, "dev", "cat", "/workspaces/shop/app.txt"))
	require.Equal(l.t, "TOKEN=abc", l.exec(host, "dev", "cat", "/workspaces/shop/.env"))
	require.Equal(l.t, "1000 600 2", l.exec(host, "dev", "stat", "-c", "%u %a %h", "/home/vscode/.agent-session"))
	require.Equal(l.t, ".agent-session", l.exec(host, "dev", "readlink", "/home/vscode/soft"))
	require.Equal(l.t, "lab-token", l.exec(host, "dev", "printenv", "API_TOKEN"))
	require.Equal(l.t, "x", l.exec(host, "dev", "sh", "-c", `cat "/home/vscode/odd dir/$(printf 'two\nlines')"`))
	require.Equal(l.t, "fifo 3145728 1577934245", l.exec(host, "dev", "sh", "-c",
		"echo $(stat -c %F /home/vscode/pipe | cut -d' ' -f1) $(stat -c %s /home/vscode/sparse) $(stat -c %Y /home/vscode/hard)"))
	require.Equal(l.t, "keep me", xattr(l.t, filepath.Join(l.bindPath(host), "app.txt"), "user.note"))
	require.Len(l.t, xattr(l.t, filepath.Join(l.volumePath(host, "devhome"), "hard"), "security.capability"), 20)
	if !l.sharedFirewallLost {
		l.exec(host, "dev", "nc", "-z", "-w", "3", "db", "5432")
	}
	services, err := host.Run(l.ctx(), "compose", "-p", labProject, "ps", "--services", "--status", "running")
	require.NoError(l.t, err)
	require.ElementsMatch(l.t, []string{"db", "dev"}, strings.Fields(services))
}

func (l *lab) requireTargetClean() {
	l.t.Helper()
	filter := "label=com.docker.compose.project=" + labProject
	for _, kind := range [][]string{{"ps", "-a", "-q"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
		out, err := l.target.Run(l.ctx(), append(kind, "--filter", filter)...)
		require.NoError(l.t, err)
		require.Empty(l.t, out, "left on the server: %v", kind)
	}
	images, err := l.target.Run(l.ctx(), "images", "-q", "--filter", "reference=devsy-move/*")
	require.NoError(l.t, err)
	require.Empty(l.t, images)
	require.NoDirExists(l.t, l.dstBind)
}

func (l *lab) plan() *Journal {
	l.t.Helper()
	l.moves++
	journal, err := BuildPlan(l.ctx(), PlanOptions{
		ID:          fmt.Sprintf("lab%d-%d", os.Getpid(), l.moves),
		Selector:    "com.docker.compose.project=" + labProject,
		Source:      l.source,
		Target:      l.target,
		HelperImage: "debian:bookworm-slim",
		PathMap:     map[string]string{filepath.Join(l.root, "laptop"): filepath.Join(l.root, "server")},
		JournalPath: filepath.Join(l.root, "journals", fmt.Sprintf("move-%d.json", l.moves)),
		KeepImages:  l.keep,
	})
	require.NoError(l.t, err)
	return journal
}

func (l *lab) engine(journal *Journal, hooks Hooks) *Engine {
	return &Engine{Journal: journal, Hooks: hooks, Logf: l.t.Logf, HealthTimeout: 60 * time.Second}
}

func (l *lab) reload(journal *Journal) *Engine {
	l.t.Helper()
	loaded, err := LoadJournal(journal.Path())
	require.NoError(l.t, err)
	return l.engine(loaded, Hooks{})
}

func crashBefore(step string) Hooks {
	return Hooks{BeforeStep: func(name string) error {
		if name == step {
			return ErrCrash
		}
		return nil
	}}
}

func crashAfter(step string) Hooks {
	return Hooks{AfterStep: func(name string) error {
		if name == step {
			return ErrCrash
		}
		return nil
	}}
}

func TestLabMove(t *testing.T) {
	l := newLab(t)
	l.requireWorkspace(l.source)

	var stepNames []string
	for _, s := range l.engine(l.plan(), Hooks{}).steps() {
		stepNames = append(stepNames, s.name)
	}
	t.Logf("steps: %v", stepNames)

	t.Run("refuses a server that already has a volume of that name", func(t *testing.T) {
		l.t = t
		_, err := l.target.Run(l.ctx(), "volume", "create", labProject+"_pgdata")
		require.NoError(t, err)
		started := l.startedAt()
		err = l.engine(l.plan(), Hooks{}).Run(l.ctx())
		require.ErrorContains(t, err, "already has volume")
		require.Equal(t, started, l.startedAt(), "the original was restarted")
		require.True(t, l.target.Exists(l.ctx(), "volume", labProject+"_pgdata"), "the server's own volume was removed")
		_, err = l.target.Run(l.ctx(), "volume", "rm", labProject+"_pgdata")
		require.NoError(t, err)
		l.requireTargetClean()
	})

	t.Run("refuses a server folder that already has files", func(t *testing.T) {
		l.t = t
		require.NoError(t, os.MkdirAll(l.dstBind, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(l.dstBind, "theirs.txt"), []byte("keep"), 0o644))
		err := l.engine(l.plan(), Hooks{}).Run(l.ctx())
		require.ErrorContains(t, err, "already has files")
		require.FileExists(t, filepath.Join(l.dstBind, "theirs.txt"))
		require.NoError(t, os.RemoveAll(l.dstBind))
		l.requireWorkspace(l.source)
		l.requireTargetClean()
	})

	for _, step := range stepNames {
		t.Run("stops dead before "+step+", then abort", func(t *testing.T) {
			l.t = t
			journal := l.plan()
			require.ErrorIs(t, l.engine(journal, crashBefore(step)).Run(l.ctx()), ErrCrash)
			require.NoError(t, l.reload(journal).Abort(l.ctx()))
			l.requireWorkspace(l.source)
			l.requireTargetClean()
		})
	}

	resumePoints := []Hooks{
		crashBefore("copy-images"),
		crashBefore("copy-volume:" + labProject + "_pgdata"),
		crashBefore("copy-bind:" + l.srcBind),
		crashBefore("create-containers"),
		crashBefore("check-target"),
		crashAfter("check-target"),
	}
	for i, hooks := range resumePoints {
		t.Run(fmt.Sprintf("stops dead at point %d, then resume and undo", i), func(t *testing.T) {
			l.t = t
			journal := l.plan()
			require.ErrorIs(t, l.engine(journal, hooks).Run(l.ctx()), ErrCrash)
			resumed := l.reload(journal)
			require.NoError(t, resumed.Run(l.ctx()))
			require.Equal(t, StateMoved, resumed.Journal.State)
			l.requireWorkspace(l.target)
			require.NoError(t, l.reload(journal).Abort(l.ctx()))
			l.requireWorkspace(l.source)
			l.requireTargetClean()
		})
	}

	for _, step := range []string{"copy-images", "copy-volume:" + labProject + "_pgdata", "copy-bind:" + l.srcBind} {
		t.Run("connection drops during "+step, func(t *testing.T) {
			l.t = t
			journal := l.plan()
			hooks := Hooks{CutStream: func(name string) int64 {
				if name == step {
					return 300
				}
				return 0
			}}
			err := l.engine(journal, hooks).Run(l.ctx())
			require.ErrorIs(t, err, ErrStreamCut)
			require.ErrorContains(t, err, "the move was undone")
			require.Equal(t, StateAborted, l.reload(journal).Journal.State)
			l.requireWorkspace(l.source)
			l.requireTargetClean()
		})
	}

	t.Run("the copy fails its check on the server", func(t *testing.T) {
		l.t = t
		journal := l.plan()
		engine := l.engine(journal, Hooks{})
		engine.VerifyCommands = map[string]string{labProject + "-dev-1": "test -e /workspaces/shop/missing"}
		err := engine.Run(l.ctx())
		require.ErrorContains(t, err, "the move was undone")
		l.requireWorkspace(l.source)
		l.requireTargetClean()
	})

	t.Run("moves, then finish removes the original", func(t *testing.T) {
		l.t = t
		_, err := l.source.Run(l.ctx(), "exec", "-d", l.container(l.source, "dev"), "sleep", "7777")
		require.NoError(t, err)
		journal := l.plan()
		engine := l.engine(journal, Hooks{})
		engine.VerifyCommands = map[string]string{
			labProject + "-db-1": "psql -U postgres -tAc 'select count(*) from orders' | grep -qx 200000",
		}
		require.NoError(t, engine.Run(l.ctx()))
		l.requireWorkspace(l.target)

		raw, err := os.ReadFile(journal.Path())
		require.NoError(t, err)
		require.NotContains(t, string(raw), "lab-secret")
		require.NotContains(t, string(raw), "lab-token")
		require.Contains(t, string(raw), "sleep 7777")

		require.NoError(t, l.reload(journal).Finish(l.ctx()))
		left, err := l.source.Run(l.ctx(), "ps", "-a", "-q", "--filter", "label=com.docker.compose.project="+labProject)
		require.NoError(t, err)
		require.Empty(t, left)
		require.FileExists(t, filepath.Join(l.srcBind, "new.txt"))
		l.requireWorkspace(l.target)
		require.ErrorContains(t, l.reload(journal).Abort(l.ctx()), "finished")
	})
}
