//go:build linux

package up

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	runtimeEndpointPath = "/provider/runtime"
	agentEndpointPath   = "/agent/devsy-linux-amd64"
)

func TestRemoteAgentContainerPreflight(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		dockerPath, root := fakeRemoteAgentDocker(t)
		args := remoteAgentContainerArgs("fixture", "/bundle", dockerPath, "/devsy")
		if err := runRemoteAgentContainerPreflight(ctx, dockerPath, "fixture", args); err != nil {
			t.Fatal(err)
		}
		calls, err := root.ReadFile("docker.calls")
		if err != nil {
			t.Fatal(err)
		}
		if want := "run\nsentinel\nprerequisites\n"; string(calls) != want {
			t.Fatalf("Docker calls = %q, want %q", calls, want)
		}
	})
	t.Run("init never gets ready", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		dockerPath, _ := fakeRemoteAgentDocker(t)
		args := remoteAgentContainerArgs("fixture", "/bundle", dockerPath, "/devsy")
		args[len(args)-1] = "exec sleep 300"
		err := runRemoteAgentContainerPreflight(ctx, dockerPath, "fixture", args)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected the readiness deadline, got %v", err)
		}
		for _, want := range []string{
			"docker run duration=",
			`last readiness probe: exit status 1; output: "sentinel missing"`,
			"container state: status=running exit_code=0 oom_killed=false",
			"container logs (last 200 lines):\ninit is stalled",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("missing %q in preflight error: %v", want, err)
			}
		}
	})
}

const fakeRemoteAgentDockerScript = `#!/bin/sh
case "$1" in
run)
  while [ "$#" -gt 4 ]; do shift; done
  if [ "$1" != "buildpack-deps:noble-curl" ] || [ "$2 $3" != "sh -c" ]; then
    printf 'unexpected image or command: %s %s %s\n' "$1" "$2" "$3" >&2
    exit 2
  fi
  case "$4" in
    "touch /tmp/devsy-agent-ready && exec sleep infinity"|"exec sleep 300") ;;
    *) printf 'unexpected init: %s\n' "$4" >&2; exit 2 ;;
  esac
  printf '%s' "$4" > "$0.state"
  printf 'run\n' > "$0.calls"
  ;;
exec)
  [ "$2" = "fixture" ] || exit 2
  case "$3 $4" in
    "test -e")
      [ "$5" = "/tmp/devsy-agent-ready" ] || exit 2
      if [ "$(cat "$0.state")" = "exec sleep 300" ]; then
        printf 'sentinel missing\n' >&2
        exit 1
      fi
      printf 'sentinel\n' >> "$0.calls"
      ;;
    "sh -c")
      case "$5" in *"msb --version"*"/usr/local/bin/docker version"*) ;; *) exit 2 ;; esac
      printf 'prerequisites\n' >> "$0.calls"
      ;;
    *) exit 2 ;;
  esac
  ;;
inspect)
  [ "$2" = "--format" ] || exit 2
  printf 'status=running exit_code=0 oom_killed=false\n'
  ;;
logs)
  [ "$2" = "--tail=200" ] && [ "$3" = "--timestamps" ] || exit 2
  printf 'init is stalled\n'
  ;;
*)
  exit 2
  ;;
esac`

func fakeRemoteAgentDocker(t *testing.T) (string, *os.Root) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := root.WriteFile("docker", []byte(fakeRemoteAgentDockerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root.Name(), "docker"), root
}

func TestRemoteAgentArtifactBaseURLUsesListenerPort(t *testing.T) {
	for _, address := range []string{"0.0.0.0:35437", "[::]:35437", "127.0.0.1:35437", "[::1]:35437"} {
		t.Run(address, func(t *testing.T) {
			got, err := remoteAgentArtifactBaseURL(address)
			if err != nil {
				t.Fatal(err)
			}
			if want := "http://host.docker.internal:35437"; got != want {
				t.Fatalf("artifact base URL = %q, want %q", got, want)
			}
		})
	}
}

func TestRemoteAgentArtifactBaseURLRejectsInvalidAddress(t *testing.T) {
	if _, err := remoteAgentArtifactBaseURL("missing-port"); err == nil {
		t.Fatal("expected an invalid listener address error")
	}
}

func TestRemoteAgentArtifactEndpointsTrackIndependentGETs(t *testing.T) {
	server := &remoteAgentArtifactServer{
		runtime: []byte("runtime binary"),
		agent:   []byte("agent binary"),
	}
	handler := server.artifactHandler()

	assertArtifactResponse(t, handler, artifactResponseExpectation{
		method: http.MethodGet,
		path:   runtimeEndpointPath,
		status: http.StatusOK,
		body:   server.runtime,
	})
	assertArtifactResponse(t, handler, artifactResponseExpectation{
		method: http.MethodGet, path: agentEndpointPath, status: http.StatusOK, body: server.agent,
	})

	if got := server.runtimeRequests.Load(); got != 1 {
		t.Fatalf("runtime GET count = %d, want 1", got)
	}
	if got := server.agentRequests.Load(); got != 1 {
		t.Fatalf("agent GET count = %d, want 1", got)
	}
}

func TestRemoteAgentArtifactEndpointMethodsAndOfflineRuntime(t *testing.T) {
	server := &remoteAgentArtifactServer{
		runtime: []byte("runtime binary"),
		agent:   []byte("agent binary"),
	}
	handler := server.artifactHandler()
	server.offline.Store(true)

	assertArtifactResponse(t, handler, artifactResponseExpectation{
		method: http.MethodGet, path: runtimeEndpointPath, status: http.StatusNotFound,
	})
	assertArtifactResponse(t, handler, artifactResponseExpectation{
		method: http.MethodGet, path: agentEndpointPath, status: http.StatusOK, body: server.agent,
	})
	assertArtifactResponse(t, handler, artifactResponseExpectation{
		method: http.MethodPost, path: runtimeEndpointPath, status: http.StatusMethodNotAllowed,
	})
	assertArtifactResponse(t, handler, artifactResponseExpectation{
		method: http.MethodPost, path: agentEndpointPath, status: http.StatusMethodNotAllowed,
	})

	if got := server.runtimeRequests.Load(); got != 1 {
		t.Fatalf("runtime GET count = %d, want the offline GET only", got)
	}
	if got := server.agentRequests.Load(); got != 1 {
		t.Fatalf("agent GET count = %d, want the successful GET only", got)
	}
}

type artifactResponseExpectation struct {
	method, path string
	status       int
	body         []byte
}

func assertArtifactResponse(t *testing.T, handler http.Handler, want artifactResponseExpectation) {
	t.Helper()
	request := httptest.NewRequest(want.method, want.path, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != want.status {
		t.Fatalf("%s %s status = %d, want %d", want.method, want.path, response.Code, want.status)
	}
	if want.body != nil && !bytes.Equal(response.Body.Bytes(), want.body) {
		t.Fatalf(
			"%s %s body = %q, want %q",
			want.method,
			want.path,
			response.Body.Bytes(),
			want.body,
		)
	}
}
