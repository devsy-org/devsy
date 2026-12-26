//go:build linux

package workspacemove

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func (l *lab) buildCLI() string {
	l.t.Helper()
	bin := filepath.Join(l.root, "bin", "movelab")
	const tool = "../../hack/movelab"
	cmd := exec.CommandContext(l.ctx(), "go", "build", "-o", bin, tool) //nolint:gosec // lab
	out, err := cmd.CombinedOutput()
	require.NoError(l.t, err, string(out))
	return bin
}

func (l *lab) cli(bin, verb, journal string) *exec.Cmd {
	args := []string{verb, "--journal", journal}
	if verb == "move" {
		args = append(args,
			"--select", "com.docker.compose.project="+labProject,
			"--source", l.source.DockerHost, "--target", l.target.DockerHost,
			"--map", filepath.Join(l.root, "laptop")+"="+filepath.Join(l.root, "server"))
	}
	return exec.CommandContext(l.ctx(), bin, args...) //nolint:gosec // lab command
}

func (l *lab) waitForStep(journal, step string) {
	l.t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if loaded, err := LoadJournal(
			journal,
		); err == nil && loaded.attempted(step) &&
			!loaded.done(step) {
			time.Sleep(400 * time.Millisecond)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	l.t.Fatalf("move never reached %s", step)
}

func (l *lab) journalPath(name string) string {
	return filepath.Join(l.root, "journals", name+".json")
}

func (l *lab) requireCLI(cmd *exec.Cmd) string {
	l.t.Helper()
	out, err := cmd.CombinedOutput()
	require.NoError(l.t, err, string(out))
	return string(out)
}

const pgdataStep = "copy-volume:" + labProject + "_pgdata"

func TestLabHardCases(t *testing.T) {
	l := newLab(t)
	bin := l.buildCLI()
	require.NoError(t, os.MkdirAll(filepath.Join(l.root, "journals"), 0o700))
	l.requireWorkspace(l.source)

	for _, step := range []string{"copy-images", pgdataStep} {
		l.run("the command is killed during "+step+", then abort",
			func() { l.killThenAbort(bin, step) })
		l.run("the command is killed during "+step+", then resume",
			func() { l.killThenResume(bin, step) })
	}
	l.run("the command is interrupted with Ctrl-C during the copy", func() { l.interrupt(bin) })
	l.run("the copy never becomes healthy on the server", l.neverHealthy)
	l.run("the server goes away during the copy and comes back later", l.serverGoesAway)
}

func (l *lab) killDuring(bin, journal, step string) {
	cmd := l.cli(bin, "move", journal)
	require.NoError(l.t, cmd.Start())
	l.waitForStep(journal, step)
	require.NoError(l.t, cmd.Process.Signal(syscall.SIGKILL))
	_ = cmd.Wait()
}

func (l *lab) killThenAbort(bin, step string) {
	journal := l.journalPath("kill-abort-" + strings.ReplaceAll(step, ":", "-"))
	l.killDuring(bin, journal, step)
	l.requireCLI(l.cli(bin, "abort", journal))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) killThenResume(bin, step string) {
	journal := l.journalPath("kill-resume-" + strings.ReplaceAll(step, ":", "-"))
	l.killDuring(bin, journal, step)
	out := l.requireCLI(l.cli(bin, "resume", journal))
	require.Contains(l.t, out, ": moved")
	l.requireWorkspace(l.target)
	l.requireCLI(l.cli(bin, "abort", journal))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) interrupt(bin string) {
	journal := l.journalPath("interrupt")
	cmd := l.cli(bin, "move", journal)
	require.NoError(l.t, cmd.Start())
	l.waitForStep(journal, "copy-images")
	require.NoError(l.t, cmd.Process.Signal(syscall.SIGINT))
	require.Error(l.t, cmd.Wait())
	loaded, err := LoadJournal(journal)
	require.NoError(l.t, err)
	require.Equal(l.t, StateAborted, loaded.State)
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) neverHealthy() {
	engine := l.engine(l.plan(), Hooks{BeforeStep: func(name string) error {
		if name != "start-target" {
			return nil
		}
		_, err := l.target.Run(l.ctx(), "run", "--rm", "-v", labProject+"_pgdata:/v",
			"debian:bookworm-slim", "rm", "/v/PG_VERSION")
		return err
	}})
	engine.HealthTimeout = 15 * time.Second
	err := engine.Run(l.ctx())
	require.ErrorContains(l.t, err, "the move was undone")
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) serverGoesAway() {
	pidFile := os.Getenv("DEVSY_TEST_MOVE_TARGET_PIDFILE")
	start := os.Getenv("DEVSY_TEST_MOVE_TARGET_START")
	if pidFile == "" || start == "" {
		l.t.Skip("set DEVSY_TEST_MOVE_TARGET_PIDFILE and DEVSY_TEST_MOVE_TARGET_START")
	}
	journal := l.plan()
	err := l.engine(journal, killOnCopy(l.daemonPid(pidFile))).Run(l.ctx())
	require.ErrorContains(l.t, err, "undo was incomplete")
	l.requireWorkspace(l.source)

	l.restartServer(start)
	require.NoError(l.t, l.reload(journal).Abort(l.ctx()))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) daemonPid(pidFile string) int {
	raw, err := os.ReadFile(filepath.Clean(pidFile)) //nolint:gosec // lab path
	require.NoError(l.t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(l.t, err)
	require.Greater(l.t, pid, 1)
	return pid
}

func killOnCopy(pid int) Hooks {
	return Hooks{CutStream: func(name string) int64 {
		if name != pgdataStep {
			return 0
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}()
		return 0
	}}
}

func (l *lab) restartServer(start string) {
	daemon := exec.CommandContext(l.ctx(), "sh", "-c", start) //nolint:gosec // lab command
	require.NoError(l.t, daemon.Start())
	require.Eventually(l.t, func() bool {
		_, err := l.target.Run(l.ctx(), "info", "--format", "{{.ID}}")
		return err == nil
	}, time.Minute, time.Second)
	l.sharedFirewallLost = true
}

func TestLabGuards(t *testing.T) {
	l := newLab(t)
	l.requireWorkspace(l.source)
	l.run("a second command on the same move is refused", l.refusesASecondCommand)
	l.run("a volume added after planning stops the move", l.noticesAChange)
	l.run("finish refuses when the original was started again", l.keepsARestartedOriginal)
}

func (l *lab) refusesASecondCommand() {
	journal := l.plan()
	require.NoError(l.t, os.MkdirAll(filepath.Dir(journal.Path()), 0o700))
	unlock, err := journal.Lock()
	require.NoError(l.t, err)
	started := l.startedAt()
	require.ErrorContains(l.t, l.engine(journal, Hooks{}).Run(l.ctx()), "another command")
	unlock()
	require.Equal(l.t, started, l.startedAt())
	l.requireTargetClean()
}

func (l *lab) noticesAChange() {
	journal := l.plan()
	journal.Fingerprint += " changed"
	err := l.engine(journal, Hooks{}).Run(l.ctx())
	require.ErrorContains(l.t, err, "changed after the move was planned")
	require.ErrorContains(l.t, err, "the move was undone")
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) keepsARestartedOriginal() {
	journal := l.plan()
	require.NoError(l.t, l.engine(journal, Hooks{}).Run(l.ctx()))
	_, err := l.source.Run(l.ctx(), "start", l.container(l.source, "db"))
	require.NoError(l.t, err)
	require.ErrorContains(l.t, l.reload(journal).Finish(l.ctx()), "started again")
	_, err = l.source.Run(l.ctx(), "stop", l.container(l.source, "db"))
	require.NoError(l.t, err)
	require.NoError(l.t, l.reload(journal).Abort(l.ctx()))
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func TestLabKeepImages(t *testing.T) {
	l := newLab(t)
	l.keep = true
	l.requireWorkspace(l.source)
	dev := "copy-layer:" + labProject + "-dev-1"

	l.run("stops dead before the container files are copied, then abort",
		func() { l.stopsBefore(dev) })
	l.run("stops dead before the container files are copied, then resume and undo",
		func() { l.resumesAndUndoes(crashBefore(dev)) })
	l.run("connection drops while the container files are copied", func() { l.cutsTheLayer(dev) })
	l.run("moves with the original images, then finish", l.movesWithOriginalImages)
}

func (l *lab) cutsTheLayer(step string) {
	err := l.engine(l.plan(), Hooks{CutStream: func(name string) int64 {
		if name == step {
			return 100
		}
		return 0
	}}).Run(l.ctx())
	require.ErrorContains(l.t, err, "the move was undone")
	l.requireWorkspace(l.source)
	l.requireTargetClean()
}

func (l *lab) movesWithOriginalImages() {
	journal := l.plan()
	require.NoError(l.t, l.engine(journal, Hooks{}).Run(l.ctx()))
	l.requireWorkspace(l.target)
	for _, service := range []string{"db", labDev} {
		require.Equal(l.t, l.imageOf(l.source, service), l.imageOf(l.target, service))
	}
	l.requireNoSecrets(journal)
	require.NoError(l.t, l.reload(journal).Finish(l.ctx()))
	l.requireWorkspace(l.target)
}

func (l *lab) imageOf(host Host, service string) string {
	out, err := host.Run(l.ctx(), "inspect", "--format", "{{.Image}}", l.container(host, service))
	require.NoError(l.t, err)
	return out
}
