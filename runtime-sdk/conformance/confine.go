package conformance

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/runtime-sdk/runtimev1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const confinePort = 3128

func listeningSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "p.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return path
}

func confine(t *testing.T, options Options) {
	s := open(t, options)
	if !s.info.GetCapabilities().GetConfine() {
		t.Skip("runtime does not advertise confinement")
	}
	s.create(t)
	id := s.request.GetWorkspaceId()
	bad := &runtimev1.ConfineRequest{WorkspaceId: id, HostSocket: "relative", Port: confinePort}
	if _, err := s.client.Confine(s.ctx, bad); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("relative socket returned %v", err)
	}
	request := &runtimev1.ConfineRequest{
		WorkspaceId: id,
		HostSocket:  listeningSocket(t),
		Port:        confinePort,
	}
	for range 2 {
		if _, err := s.client.Confine(s.ctx, request); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		release := &runtimev1.ReleaseRequest{WorkspaceId: id}
		if _, err := s.client.Release(s.ctx, release); err != nil {
			t.Fatal(err)
		}
	}
}
