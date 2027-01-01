package relay

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"sync"
	"time"
)

const (
	CommandName = "pool-events-relay"

	connected  = byte(1)
	retryPause = time.Second
	closeGrace = 2 * time.Second
)

func Serve(ctx context.Context, socket string, in io.Reader, out io.Writer) error {
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	context.AfterFunc(ctx, func() { _ = listener.Close() })
	input, feed := io.Pipe()
	go func() {
		_, err := io.Copy(feed, in)
		feed.CloseWithError(err)
		cancel()
	}()
	defer func() { _ = input.Close() }()
	conn, err := listener.Accept()
	if err != nil {
		return ctx.Err()
	}
	if _, err := out.Write([]byte{connected}); err != nil {
		_ = conn.Close()
		return err
	}
	join(ctx, conn, input, out)
	return nil
}

type Dialer func(ctx context.Context, in io.Reader, out io.Writer) error

func Bridge(ctx context.Context, hubSocket string, remote Dialer) {
	for ctx.Err() == nil {
		bridgeOnce(ctx, hubSocket, remote)
		select {
		case <-ctx.Done():
		case <-time.After(retryPause):
		}
	}
}

func bridgeOnce(ctx context.Context, hubSocket string, remote Dialer) {
	remoteCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	fromRemote, remoteOut := io.Pipe()
	remoteIn, toRemote := io.Pipe()
	defer context.AfterFunc(ctx, func() {
		_ = toRemote.Close()
		time.AfterFunc(closeGrace, cancel)
	})()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := remote(remoteCtx, remoteIn, remoteOut)
		remoteOut.CloseWithError(err)
		_ = remoteIn.Close()
	}()
	defer func() {
		_ = fromRemote.Close()
		_ = toRemote.Close()
		select {
		case <-done:
		case <-time.After(closeGrace):
			cancel()
			<-done
		}
	}()
	var first [1]byte
	if _, err := io.ReadFull(fromRemote, first[:]); err != nil || first[0] != connected {
		return
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", hubSocket)
	if err != nil {
		return
	}
	join(ctx, conn, fromRemote, toRemote)
}

func join(ctx context.Context, conn net.Conn, in io.ReadCloser, out io.Writer) {
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = conn.Close()
			_ = in.Close()
		})
	}
	defer stop()
	defer context.AfterFunc(ctx, stop)()
	var copies sync.WaitGroup
	copies.Go(func() {
		_, _ = io.Copy(conn, in)
		stop()
	})
	_, _ = io.Copy(out, conn)
	stop()
	copies.Wait()
}
