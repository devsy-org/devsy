//go:build !windows

package login

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"sync"
	"testing"
	"time"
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

func (s *LoginSuite) TestTypedPasswordNeverAppearsOnTheTerminalOrInOutputOrLogs() {
	master, slave, before := openTerminal(s.T())
	screen := &lockedBuffer{}
	go func() { _, _ = io.Copy(screen, master) }()
	logs := captureLogs(s.T())
	s.cmd.In = slave
	s.cmd.Out = io.MultiWriter(slave, s.out)
	s.cmd.ErrOut = io.MultiWriter(slave, s.errOut)
	s.cmd.useTerminalInput()
	s.Require().NotNil(s.cmd.readSecret, "a terminal on stdin must select the no-echo reader")
	done := make(chan error, 1)
	go func() { done <- s.run() }()

	s.waitForScreen(screen, "Email: ")
	_, err := master.WriteString(userEmail + "\n")
	s.Require().NoError(err)
	waitForRawMode(s.T(), int(slave.Fd()), before)
	_, err = master.WriteString(probeSecret + "\n")
	s.Require().NoError(err)

	select {
	case runErr := <-done:
		s.Require().NoError(runErr)
	case <-time.After(5 * time.Second):
		s.T().Fatal("login did not finish")
	}
	s.Equal(probeSecret, s.gateway.loginBodies[0]["password"])
	s.Contains(
		screen.String(),
		userEmail,
		"the email is echoed, so the capture does see typed input",
	)
	s.Contains(screen.String(), "Password: ")
	s.NotContains(screen.String(), probeSecret)
	s.NotContains(logs.String(), probeSecret)
	s.requireNoSecrets(nil)
}

func (s *LoginSuite) waitForScreen(screen *lockedBuffer, want string) {
	s.T().Helper()
	s.Require().Eventually(func() bool {
		return bytes.Contains([]byte(screen.String()), []byte(want))
	}, 3*time.Second, 5*time.Millisecond, "the terminal never showed %q", want)
}
