//go:build !windows

package login

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func skipWithoutTerminal(t *testing.T) {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("no pseudo terminal on this host: %v", err)
	}
	_ = master.Close()
	_ = slave.Close()
}

func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	logs := &lockedBuffer{}
	prevLogger, prevWriter, prevFlags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(
		slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	)
	t.Cleanup(func() {
		slog.SetDefault(prevLogger)
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
	})
	return logs
}

// loginTerminal is a pseudo terminal that a login run reads from and writes to.
type loginTerminal struct {
	master, slave *os.File
	screen        *lockedBuffer
	readerDone    chan struct{}
	finished      chan struct{}
	started       bool
	runErr        error
}

const screenFlushed = "[screen-flushed]"

func (s *LoginSuite) openLoginTerminal() (*loginTerminal, *term.State) {
	master, slave, before := openTerminal(s.T())
	lt := &loginTerminal{
		master: master, slave: slave, screen: &lockedBuffer{},
		readerDone: make(chan struct{}), finished: make(chan struct{}),
	}
	go func() {
		defer close(lt.readerDone)
		_, _ = io.Copy(lt.screen, master)
	}()
	s.T().Cleanup(lt.shutdown)
	return lt, before
}

// shutdown runs even when the test failed half way. It feeds the prompt a line so
// the login goroutine returns, then closes the slave so the screen reader ends,
// so closing the master cannot block.
func (lt *loginTerminal) shutdown() {
	_, _ = lt.master.WriteString("\r\n\r\n")
	if lt.started {
		waitClosed(lt.finished, 5*time.Second)
	}
	_ = lt.slave.Close()
	waitClosed(lt.readerDone, 3*time.Second)
	_ = lt.master.Close()
}

func waitClosed(done <-chan struct{}, limit time.Duration) {
	select {
	case <-done:
	case <-time.After(limit):
	}
}

func (s *LoginSuite) startLogin(lt *loginTerminal) {
	lt.started = true
	go func() {
		defer close(lt.finished)
		lt.runErr = s.run()
	}()
}

// flushScreen writes a marker through the terminal and waits for it. The terminal
// delivers output in order, so everything echoed earlier has been captured by then.
func (s *LoginSuite) flushScreen(lt *loginTerminal) {
	s.T().Helper()
	_, err := lt.slave.WriteString("\n" + screenFlushed)
	s.Require().NoError(err)
	s.waitForScreen(lt.screen, screenFlushed)
}

func (s *LoginSuite) TestTypedPasswordNeverAppearsOnTheTerminalOrInOutputOrLogs() {
	skipWithoutTerminal(s.T())
	lt, before := s.openLoginTerminal()
	logs := captureLogs(s.T())
	s.cmd.In = lt.slave
	s.cmd.Out = io.MultiWriter(lt.slave, s.out)
	s.cmd.ErrOut = io.MultiWriter(lt.slave, s.errOut)
	s.cmd.useTerminalInput()
	s.Require().NotNil(s.cmd.readSecret, "a terminal on stdin must select the no-echo reader")
	s.startLogin(lt)

	s.waitForScreen(lt.screen, "Email: ")
	_, err := lt.master.WriteString(userEmail + "\n")
	s.Require().NoError(err)
	s.waitForScreen(lt.screen, userEmail)
	waitForRawMode(s.T(), int(lt.slave.Fd()), before)
	_, err = lt.master.WriteString(probeSecret + "\n")
	s.Require().NoError(err)

	select {
	case <-lt.finished:
		s.Require().NoError(lt.runErr)
	case <-time.After(5 * time.Second):
		s.T().Fatal("login did not finish")
	}
	s.flushScreen(lt)
	s.server.Close()
	s.Equal(probeSecret, s.gateway.loginBodies[0]["password"])
	s.Contains(lt.screen.String(), "Password: ")
	s.NotContains(lt.screen.String(), probeSecret)
	s.NotContains(logs.String(), probeSecret)
	s.requireNoSecrets(nil)
}

func (s *LoginSuite) waitForScreen(screen *lockedBuffer, want string) {
	s.T().Helper()
	s.Require().Eventually(func() bool {
		return bytes.Contains([]byte(screen.String()), []byte(want))
	}, 3*time.Second, 5*time.Millisecond, "the terminal never showed %q", want)
}
