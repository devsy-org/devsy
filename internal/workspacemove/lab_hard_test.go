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
	cmd := exec.Command("go", "build", "-o", bin, "../../hack/movelab")
	out, err := cmd.CombinedOutput()
	require.NoError(l.t, err, string(out))
	return bin
}

func (l *lab) cli(bin, verb, journal string, extra ...string) *exec.Cmd {
	args := []string{verb, "--journal", journal}
	if verb == "move" {
		args = append(args,
			"--select", "com.docker.compose.project="+labProject,
			"--source", l.source.DockerHost, "--target", l.target.DockerHost,
			"--map", filepath.Join(l.root, "laptop")+"="+filepath.Join(l.root, "server"))
	}
	return exec.Command(bin, append(args, extra...)...)
}

func (l *lab) waitForStep(journal, step string) {
	l.t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if loaded, err := LoadJournal(journal); err == nil && loaded.attempted(step) && !loaded.done(step) {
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

func TestLabHardCases(t *testing.T) {
	l := newLab(t)
	bin := l.buildCLI()
	require.NoError(t, os.MkdirAll(filepath.Join(l.root, "journals"), 0o700))
	l.requireWorkspace(l.source)
	pgdata := "copy-volume:" + labProject + "_pgdata"

	for _, step := range []string{"copy-images", pgdata} {
		t.Run("the command is killed during "+step+", then abort", func(t *testing.T) {
			l.t = t
			journal := l.journalPath("kill-abort-" + strings.ReplaceAll(step, ":", "-"))
			cmd := l.cli(bin, "move", journal)
			require.NoError(t, cmd.Start())
			l.waitForStep(journal, step)
			require.NoError(t, cmd.Process.Signal(syscall.SIGKILL))
			_ = cmd.Wait()
			l.requireCLI(l.cli(bin, "abort", journal))
			l.requireWorkspace(l.source)
			l.requireTargetClean()
		})
		t.Run("the command is killed during "+step+", then resume", func(t *testing.T) {
			l.t = t
			journal := l.journalPath("kill-resume-" + strings.ReplaceAll(step, ":", "-"))
			cmd := l.cli(bin, "move", journal)
			require.NoError(t, cmd.Start())
			l.waitForStep(journal, step)
			require.NoError(t, cmd.Process.Signal(syscall.SIGKILL))
			_ = cmd.Wait()
			out := l.requireCLI(l.cli(bin, "resume", journal))
			require.Contains(t, out, ": moved")
			l.requireWorkspace(l.target)
			l.requireCLI(l.cli(bin, "abort", journal))
			l.requireWorkspace(l.source)
			l.requireTargetClean()
		})
	}

	t.Run("the command is interrupted with Ctrl-C during the copy", func(t *testing.T) {
		l.t = t
		journal := l.journalPath("interrupt")
		cmd := l.cli(bin, "move", journal)
		require.NoError(t, cmd.Start())
		l.waitForStep(journal, "copy-images")
		require.NoError(t, cmd.Process.Signal(syscall.SIGINT))
		require.Error(t, cmd.Wait())
		loaded, err := LoadJournal(journal)
		require.NoError(t, err)
		require.Equal(t, StateAborted, loaded.State)
		l.requireWorkspace(l.source)
		l.requireTargetClean()
	})

	t.Run("the copy never becomes healthy on the server", func(t *testing.T) {
		l.t = t
		journal := l.plan()
		engine := l.engine(journal, Hooks{BeforeStep: func(name string) error {
			if name != "start-target" {
				return nil
			}
			_, err := l.target.Run(l.ctx(), "run", "--rm", "-v", labProject+"_pgdata:/v",
				"debian:bookworm-slim", "rm", "/v/PG_VERSION")
			return err
		}})
		engine.HealthTimeout = 15 * time.Second
		err := engine.Run(l.ctx())
		require.ErrorContains(t, err, "the move was undone")
		l.requireWorkspace(l.source)
		l.requireTargetClean()
	})

	t.Run("the server goes away during the copy and comes back later", func(t *testing.T) {
		l.t = t
		pidFile, start := os.Getenv("DEVSY_TEST_MOVE_TARGET_PIDFILE"), os.Getenv("DEVSY_TEST_MOVE_TARGET_START")
		if pidFile == "" || start == "" {
			t.Skip("set DEVSY_TEST_MOVE_TARGET_PIDFILE and DEVSY_TEST_MOVE_TARGET_START")
		}
		journal := l.plan()
		engine := l.engine(journal, Hooks{CutStream: func(name string) int64 {
			if name == pgdata {
				go func() {
					time.Sleep(300 * time.Millisecond)
					raw, _ := os.ReadFile(pidFile)
					pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}()
			}
			return 0
		}})
		err := engine.Run(l.ctx())
		require.ErrorContains(t, err, "undo was incomplete")
		l.requireWorkspace(l.source)

		daemon := exec.Command("sh", "-c", start)
		require.NoError(t, daemon.Start())
		require.Eventually(t, func() bool {
			_, err := l.target.Run(l.ctx(), "info", "--format", "{{.ID}}")
			return err == nil
		}, time.Minute, time.Second)
		l.sharedFirewallLost = true
		require.NoError(t, l.reload(journal).Abort(l.ctx()))
		l.requireWorkspace(l.source)
		l.requireTargetClean()
	})
}
