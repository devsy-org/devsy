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

const (
	labProject = "shoplab"
	labDev     = "dev"
)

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

func (l *lab) host(dir, name string, args ...string) {
	l.t.Helper()
	cmd := exec.CommandContext(l.ctx(), name, args...) //nolint:gosec // lab commands
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "DOCKER_HOST="+l.source.DockerHost)
	out, err := cmd.CombinedOutput()
	require.NoError(l.t, err, "%s %v: %s", name, args, out)
}

const labOrders = "create table orders as select g as id, md5(g::text) as note " +
	"from generate_series(1,200000) g"

var labContainerFiles = []string{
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
	"rm /etc/motd && echo 'export LAB=1' >> /etc/profile",
	"mkdir -p /opt/lab/deep && echo nested > /opt/lab/deep/file",
	"chown -R 1000:1000 /opt/lab && chmod 700 /opt/lab/deep",
	"chmod 700 /etc/apk && chown 1000:1000 /etc/apk",
}

func (l *lab) seed() {
	l.seedProject()
	l.host(filepath.Dir(l.srcBind), "docker", "compose", "up", "-d", "--wait")
	l.exec(l.source, "db", "psql", "-U", "postgres", "-c", labOrders)
	l.exec(l.source, labDev, "sh", "-c", strings.Join(labContainerFiles, " && "))
	l.seedAttributes()
}

func (l *lab) write(path, content string) {
	l.t.Helper()
	require.NoError(l.t, os.WriteFile(path, []byte(content), 0o600))
	require.NoError(l.t, os.Chmod(path, 0o644)) //nolint:gosec // the lab container reads it
}

func (l *lab) seedProject() {
	require.NoError(l.t, os.MkdirAll(l.srcBind, 0o750))
	l.write(filepath.Join(filepath.Dir(l.srcBind), "compose.yaml"), labCompose)
	write := func(name, content string) { l.write(filepath.Join(l.srcBind, name), content) }
	write("app.txt", "version 1\n")
	write(".gitignore", ".env\n")
	l.host(l.srcBind, "git", "init", "-q", "-b", "main")
	l.host(l.srcBind, "git", "add", ".")
	l.host(l.srcBind, "git", "-c", "user.name=lab", "-c", "user.email=lab@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "first")
	write("app.txt", "version 2, not committed\n")
	write("new.txt", "untracked\n")
	write(".env", "TOKEN=abc\n")
}

func (l *lab) seedAttributes() {
	require.NoError(l.t,
		syscall.Setxattr(filepath.Join(l.srcBind, "app.txt"), "user.note", []byte("keep me"), 0))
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
	out, err := host.Run(
		l.ctx(),
		"volume",
		"inspect",
		"--format",
		"{{.Mountpoint}}",
		labProject+"_"+name,
	)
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
	out, err := l.source.Run(
		l.ctx(),
		"inspect",
		"--format",
		"{{.State.StartedAt}}",
		l.container(l.source, "db"),
	)
	require.NoError(l.t, err)
	return out
}

type labCheck struct {
	want    string
	service string
	command []string
}

func shell(want, script string) labCheck {
	return labCheck{want: want, service: labDev, command: []string{"sh", "-c", script}}
}

var labChecks = []labCheck{
	{"200000|20000100000", "db", []string{
		"psql", "-U", "postgres", "-tAc", "select count(*), sum(id) from orders",
	}},
	shell("labtool ok", "labtool"),
	shell("gone export LAB=1 nested 1000 700 1000 700",
		"echo $(test -e /etc/motd || echo gone) $(tail -1 /etc/profile) $(cat /opt/lab/deep/file) "+
			"$(stat -c '%u %a' /opt/lab/deep) $(stat -c '%u %a' /etc/apk)"),
	shell("M app.txt\n?? new.txt",
		"git -c safe.directory='*' -C /workspaces/shop status --porcelain"),
	shell("version 2, not committed", "cat /workspaces/shop/app.txt"),
	shell("TOKEN=abc", "cat /workspaces/shop/.env"),
	shell("1000 600 2", "stat -c '%u %a %h' /home/vscode/.agent-session"),
	shell(".agent-session", "readlink /home/vscode/soft"),
	shell("lab-token", "printenv API_TOKEN"),
	shell("x", `cat "/home/vscode/odd dir/$(printf 'two\nlines')"`),
	shell("fifo 3145728 1577934245",
		"echo $(stat -c %F /home/vscode/pipe | cut -d' ' -f1) "+
			"$(stat -c %s /home/vscode/sparse) $(stat -c %Y /home/vscode/hard)"),
}

func (l *lab) requireWorkspace(host Host) {
	l.t.Helper()
	for _, check := range labChecks {
		require.Equal(l.t, check.want, l.exec(host, check.service, check.command...))
	}
	require.Equal(l.t, "keep me",
		xattr(l.t, filepath.Join(l.bindPath(host), "app.txt"), "user.note"))
	require.Len(l.t,
		xattr(l.t, filepath.Join(l.volumePath(host, "devhome"), "hard"), "security.capability"),
		20)
	l.requireServices(host)
}

func (l *lab) requireServices(host Host) {
	l.t.Helper()
	if !l.sharedFirewallLost {
		l.exec(host, labDev, "nc", "-z", "-w", "3", "db", "5432")
	}
	services, err := host.Run(l.ctx(),
		"compose", "-p", labProject, "ps", "--services", "--status", "running")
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
		PathMap: map[string]string{
			filepath.Join(l.root, "laptop"): filepath.Join(l.root, "server"),
		},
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

	l.run("refuses a server that already has a volume of that name", l.refusesATakenVolume)
	l.run("refuses a server folder that already has files", l.refusesAFolderWithFiles)
	l.run("sets a folder with files aside and puts it back on undo", l.setsAFolderAside)
	l.run("refuses a folder that both sides see", l.refusesASharedFolder)
	for _, step := range stepNames {
		l.run("stops dead before "+step+", then abort", func() { l.stopsBefore(step) })
	}
	for i, hooks := range l.resumePoints() {
		l.run(fmt.Sprintf("stops dead at point %d, then resume and undo", i),
			func() { l.resumesAndUndoes(hooks) })
	}
	steps := []string{
		"copy-images",
		"copy-volume:" + labProject + "_pgdata",
		"copy-bind:" + l.srcBind,
	}
	for _, step := range steps {
		l.run("connection drops during "+step, func() { l.dropsDuring(step) })
	}
	l.run("the copy fails its check on the server", l.failsItsCheck)
	l.run("moves, then finish removes the original", l.movesAndFinishes)
}

func (l *lab) run(name string, test func()) {
	parent := l.t
	parent.Run(name, func(t *testing.T) {
		l.t = t
		test()
	})
	l.t = parent
}

func (l *lab) refusesATakenVolume() {
	_, err := l.target.Run(l.ctx(), "volume", "create", labProject+"_pgdata")
	require.NoError(l.t, err)
	started := l.startedAt()
	err = l.engine(l.plan(), Hooks{}).Run(l.ctx())
	require.ErrorContains(l.t, err, "already has volume")
	require.Equal(l.t, started, l.startedAt(), "the original was restarted")
	require.True(l.t, l.target.Exists(l.ctx(), "volume", labProject+"_pgdata"),
		"the server's own volume was removed")
	_, err = l.target.Run(l.ctx(), "volume", "rm", labProject+"_pgdata")
	require.NoError(l.t, err)
	l.requireTargetClean()
}

func (l *lab) theirs() string {
	require.NoError(l.t, os.MkdirAll(l.dstBind, 0o750))
	file := filepath.Join(l.dstBind, "theirs.txt")
	l.write(file, "keep")
	return file
}

func (l *lab) refusesAFolderWithFiles() {
	file := l.theirs()
	err := l.engine(l.plan(), Hooks{}).Run(l.ctx())
	require.ErrorContains(l.t, err, "already has files")
	require.FileExists(l.t, file)
	require.NoError(l.t, os.RemoveAll(l.dstBind))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) setsAFolderAside() {
	for _, hooks := range []Hooks{{}, crashAfter("set-aside:" + l.dstBind), crashBefore("check-target")} {
		file := l.theirs()
		journal := l.plan()
		journal.SetAside = true
		err := l.engine(journal, hooks).Run(l.ctx())
		if hooks.BeforeStep == nil && hooks.AfterStep == nil {
			require.NoError(l.t, err)
		} else {
			require.ErrorIs(l.t, err, ErrCrash)
			require.DirExists(l.t, journal.AsidePath(l.dstBind))
		}
		if err == nil {
			require.FileExists(l.t, filepath.Join(journal.AsidePath(l.dstBind), "theirs.txt"))
			require.NoFileExists(l.t, file)
		}
		require.NoError(l.t, l.reload(journal).Abort(l.ctx()))
		require.FileExists(l.t, file)
		require.NoDirExists(l.t, journal.AsidePath(l.dstBind))
		require.NoError(l.t, os.RemoveAll(l.dstBind))
		l.requireWorkspace(l.source)
		l.requireTargetClean()
	}
}

func (l *lab) refusesASharedFolder() {
	journal := l.plan()
	journal.SetAside = true
	for i := range journal.Binds {
		journal.Binds[i].Target = journal.Binds[i].Source
	}
	err := l.engine(journal, Hooks{}).Run(l.ctx())
	require.ErrorContains(l.t, err, "see the same folder")
	require.NoDirExists(l.t, journal.AsidePath(l.srcBind))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) stopsBefore(step string) {
	journal := l.plan()
	require.ErrorIs(l.t, l.engine(journal, crashBefore(step)).Run(l.ctx()), ErrCrash)
	require.NoError(l.t, l.reload(journal).Abort(l.ctx()))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) resumePoints() []Hooks {
	return []Hooks{
		crashBefore("copy-images"),
		crashBefore("copy-volume:" + labProject + "_pgdata"),
		crashBefore("copy-bind:" + l.srcBind),
		crashBefore("create-containers"),
		crashBefore("check-target"),
		crashAfter("check-target"),
	}
}

func (l *lab) resumesAndUndoes(hooks Hooks) {
	journal := l.plan()
	require.ErrorIs(l.t, l.engine(journal, hooks).Run(l.ctx()), ErrCrash)
	resumed := l.reload(journal)
	require.NoError(l.t, resumed.Run(l.ctx()))
	require.Equal(l.t, StateMoved, resumed.Journal.State)
	l.requireWorkspace(l.target)
	require.NoError(l.t, l.reload(journal).Abort(l.ctx()))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) dropsDuring(step string) {
	journal := l.plan()
	hooks := Hooks{CutStream: func(name string) int64 {
		if name == step {
			return 300
		}
		return 0
	}}
	err := l.engine(journal, hooks).Run(l.ctx())
	require.ErrorIs(l.t, err, ErrStreamCut)
	require.ErrorContains(l.t, err, "the move was undone")
	require.Equal(l.t, StateAborted, l.reload(journal).Journal.State)
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) failsItsCheck() {
	engine := l.engine(l.plan(), Hooks{})
	engine.VerifyCommands = map[string]string{
		labProject + "-dev-1": "test -e /workspaces/shop/missing",
	}
	err := engine.Run(l.ctx())
	require.ErrorContains(l.t, err, "the move was undone")
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) movesAndFinishes() {
	_, err := l.source.Run(l.ctx(), "exec", "-d", l.container(l.source, labDev), "sleep", "7777")
	require.NoError(l.t, err)
	journal := l.plan()
	engine := l.engine(journal, Hooks{})
	engine.VerifyCommands = map[string]string{
		labProject + "-db-1": "psql -U postgres -tAc 'select count(*) from orders' | grep -qx 200000",
	}
	require.NoError(l.t, engine.Run(l.ctx()))
	l.requireWorkspace(l.target)
	l.requireNoSecrets(journal)
	l.requireFinished(journal)
}

func (l *lab) requireNoSecrets(journal *Journal) {
	raw, err := os.ReadFile(journal.Path())
	require.NoError(l.t, err)
	require.NotContains(l.t, string(raw), "lab-secret")
	require.NotContains(l.t, string(raw), "lab-token")
}

func (l *lab) requireFinished(journal *Journal) {
	require.NoError(l.t, l.reload(journal).Finish(l.ctx()))
	left, err := l.source.Run(l.ctx(),
		"ps", "-a", "-q", "--filter", "label=com.docker.compose.project="+labProject)
	require.NoError(l.t, err)
	require.Empty(l.t, left)
	require.FileExists(l.t, filepath.Join(l.srcBind, "new.txt"))
	l.requireWorkspace(l.target)
	require.ErrorContains(l.t, l.reload(journal).Abort(l.ctx()), "finished")
}
