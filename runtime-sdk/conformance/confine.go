package conformance

import (
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/runtime-sdk/runtimev1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const confinePort = 3128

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
		HostSocket:  filepath.Join(t.TempDir(), "proxy.sock"),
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
