package resume

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStreamSurvivesRepeatedCuts(t *testing.T) {
	client := NewStream(Options{PingInterval: 50 * time.Millisecond, SilenceLimit: time.Second})
	server := NewStream(Options{SilenceLimit: time.Second})

	payload := make([]byte, 8*1024*1024)
	_, err := rand.Read(payload)
	require.NoError(t, err)

	stop := make(chan struct{})
	var links sync.WaitGroup
	links.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			a, b := net.Pipe()
			var pair sync.WaitGroup
			pair.Go(func() { _ = client.Attach(a) })
			pair.Go(func() { _ = server.Attach(b) })
			time.Sleep(30 * time.Millisecond)
			_ = a.Close()
			_ = b.Close()
			pair.Wait()
			if client.Finished() && server.Finished() {
				return
			}
		}
	})

	echoed := make(chan struct{})
	go func() {
		defer close(echoed)
		_, _ = io.Copy(server, server)
		_ = server.Close()
	}()
	go func() {
		_, _ = client.Write(payload)
	}()

	got := make([]byte, len(payload))
	_, err = io.ReadFull(client, got)
	require.NoError(t, err)
	require.True(t, bytes.Equal(payload, got))

	require.NoError(t, client.Close())
	<-echoed
	close(stop)
	links.Wait()
}

func TestStreamReportsCleanCloseToPeer(t *testing.T) {
	client := NewStream(Options{})
	server := NewStream(Options{})
	a, b := net.Pipe()
	done := make(chan error, 2)
	go func() { done <- client.Attach(a) }()
	go func() { done <- server.Attach(b) }()

	_, err := client.Write([]byte("bye"))
	require.NoError(t, err)
	require.NoError(t, client.Close())

	got, err := io.ReadAll(server)
	require.NoError(t, err)
	require.Equal(t, "bye", string(got))
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	require.True(t, server.RemoteClosed())
}
