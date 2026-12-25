package transport

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

const testOSWindows = "windows"

func TestCallbackConnEchoAndWait(t *testing.T) {
	conn, err := OpenCallbackConn(
		context.Background(),
		func(_ context.Context, stdin io.Reader, stdout io.Writer) error {
			_, err := io.Copy(stdout, stdin)
			return err
		},
		CallbackConnOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	input := []byte("managed callback")
	readDone := make(chan error, 1)
	go func() {
		_, err := conn.Write(input)
		if err != nil {
			readDone <- err
			return
		}
		output := make([]byte, len(input))
		_, err = io.ReadFull(conn, output)
		if err == nil && string(output) != string(input) {
			err = errors.New("echo mismatch")
		}
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("callback echo timed out")
	}
}

func TestCallbackConnPreservesErrorAndUnblocksOnClose(t *testing.T) {
	wantErr := errors.New("callback failed")
	conn, err := OpenCallbackConn(
		context.Background(),
		func(_ context.Context, _ io.Reader, _ io.Writer) error {
			return wantErr
		},
		CallbackConnOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := conn.Wait(); !errors.Is(err, wantErr) {
		t.Fatalf("Wait() = %v, want %v", err, wantErr)
	}
	if err := conn.Wait(); !errors.Is(err, wantErr) {
		t.Fatalf("second Wait() = %v, want %v", err, wantErr)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
}

func TestCallbackConnConcurrentClose(t *testing.T) {
	conn, err := OpenCallbackConn(
		context.Background(),
		func(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
			<-ctx.Done()
			return ctx.Err()
		},
		CallbackConnOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	for range 32 {
		go func() {
			_ = conn.Close()
			done <- struct{}{}
		}()
	}
	for range 32 {
		<-done
	}
	if err := conn.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait() = %v, want context.Canceled", err)
	}
}
