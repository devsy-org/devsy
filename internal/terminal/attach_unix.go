//go:build !windows

package terminal

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/term"
)

const (
	dirMode      = 0o700
	startTimeout = 5 * time.Second
	retryDelay   = 20 * time.Millisecond
)

func socketPath(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	dir := "/tmp/devsy-terminals-" + strconv.Itoa(os.Geteuid())
	if err := privateDir(dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".sock"), nil
}

func privateDir(dir string) error {
	if err := os.Mkdir(dir, dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(stat.Uid) != os.Geteuid() || info.Mode().Perm() != dirMode {
		return fmt.Errorf("%s is not a private directory of this user", dir)
	}
	return nil
}

func Host(name string) error {
	path, err := socketPath(name)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile( //nolint:gosec // G304: inside the user's private directory
		path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil
	}
	_ = os.Remove(path)
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", path)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()

	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	//nolint:gosec // G204: the user's own shell
	cmd := exec.CommandContext(context.Background(), shell, "-l")
	cmd.Env = append(os.Environ(), "DEVSY_SESSION="+name)
	return serve(listener, cmd)
}

func Attach(name string, hostArgs []string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("a named session needs a terminal")
	}
	path, err := socketPath(name)
	if err != nil {
		return err
	}
	conn, err := dial(path)
	if err != nil {
		if err := spawn(hostArgs); err != nil {
			return fmt.Errorf("start session %s: %w", name, err)
		}
		if conn, err = waitFor(path); err != nil {
			return fmt.Errorf("start session %s: %w", name, err)
		}
	}
	defer func() { _ = conn.Close() }()
	return relay(conn, os.Stdin, os.Stdout)
}

func dial(path string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}

func waitFor(path string) (net.Conn, error) {
	deadline := time.Now().Add(startTimeout)
	for {
		conn, err := dial(path)
		if err == nil || time.Now().After(deadline) {
			return conn, err
		}
		time.Sleep(retryDelay)
	}
}

func spawn(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	//nolint:gosec // G204: re-runs this program
	cmd := exec.CommandContext(context.Background(), exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func relay(conn net.Conn, in *os.File, out io.Writer) error {
	fd := int(in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("a named session needs a terminal: %w", err)
	}
	defer func() { _ = term.Restore(fd, state) }()

	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)
	resized <- syscall.SIGWINCH

	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, conn)
		close(ended)
	}()
	forward(attachment{conn, fd, readChunks(in), resized, ended})
	<-ended
	return nil
}

func readChunks(in io.Reader) <-chan []byte {
	chunks := make(chan []byte)
	go func() {
		for {
			buf := make([]byte, maxFrame)
			n, err := in.Read(buf)
			if n > 0 {
				chunks <- buf[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	return chunks
}

type attachment struct {
	conn    net.Conn
	fd      int
	input   <-chan []byte
	resized <-chan os.Signal
	ended   <-chan struct{}
}

func forward(a attachment) {
	var err error
	for err == nil {
		select {
		case <-a.ended:
			return
		case p := <-a.input:
			err = writeFrame(a.conn, frameData, p)
		case <-a.resized:
			err = sendSize(a.conn, a.fd)
		}
	}
}

func sendSize(conn net.Conn, fd int) error {
	cols, rows, sizeErr := term.GetSize(fd)
	if sizeErr == nil {
		size := make([]byte, sizeBytes)
		binary.BigEndian.PutUint16(size, uint16(rows))     //nolint:gosec // a terminal size
		binary.BigEndian.PutUint16(size[2:], uint16(cols)) //nolint:gosec // a terminal size
		return writeFrame(conn, frameSize, size)
	}
	return nil
}
