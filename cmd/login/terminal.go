package login

import (
	"errors"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

var errInterrupted = errors.New("interrupted")

// useTerminalInput reads the password without echo when stdin is a terminal.
func (c *Cmd) useTerminalInput() {
	file, ok := c.In.(*os.File)
	if !ok {
		return
	}
	fd := int(file.Fd())
	if !term.IsTerminal(fd) {
		return
	}
	c.readSecret = func() (string, error) { return readPassword(fd) }
}

// readPassword reads a line without echo. Ctrl-C keeps signals enabled while
// the terminal is raw, so a signal would end the process with echo still off.
// The signal is caught here instead, and the terminal is restored first.
func readPassword(fd int) (string, error) {
	state, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	type result struct {
		secret []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		secret, err := term.ReadPassword(fd)
		done <- result{secret, err}
	}()
	select {
	case r := <-done:
		return string(r.secret), r.err
	case <-signals:
		_ = term.Restore(fd, state)
		return "", errInterrupted
	}
}
