package daemonclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"testing"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	"github.com/devsy-org/devsy/pkg/platform/kube"
	"github.com/devsy-org/devsy/pkg/status"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

type taskTestTransport func(*http.Request) (*http.Response, error)

func (f taskTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func taskTestWait(t *testing.T, transport taskTestTransport) taskWait {
	t.Helper()
	management, err := kube.NewForConfig(&rest.Config{
		Host:      "https://platform.example",
		Transport: transport,
	})
	require.NoError(t, err)
	instance := &managementv1.DevsyWorkspaceInstance{}
	instance.Namespace = "test"
	instance.Name = "workspace"
	return taskWait{
		managementClient: management,
		instance:         instance,
		taskID:           "task",
		reporter:         status.Nop(),
	}
}

func taskTestResponse(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestObserveTaskReturnsLogResult(t *testing.T) {
	for _, tc := range []struct {
		name     string
		logs     string
		exitCode int
		wantErr  string
	}{
		{name: "nonzero exit", logs: "{\"type\":6,\"exitCode\":7}\n", exitCode: 7},
		{name: "invalid log", logs: "not JSON\n", exitCode: -1, wantErr: "error parsing JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait := taskTestWait(t, func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || path.Base(req.URL.Path) != "log" {
					return nil, unexpectedTaskTestRequest(req)
				}
				return taskTestResponse(http.StatusOK, tc.logs), nil
			})
			exitCode, err := observeTask(t.Context(), wait)
			require.Equal(t, tc.exitCode, exitCode)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestObserveTaskReturnsCancellationResult(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
	}{
		{name: "success", code: http.StatusOK},
		{name: "rejected", code: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			wait := taskTestWait(t, func(req *http.Request) (*http.Response, error) {
				return taskCancellationResponse(req, cancel, tc.code)
			})
			exitCode, err := observeTask(ctx, wait)
			require.Zero(t, exitCode)
			if tc.code == http.StatusForbidden {
				require.True(t, apierrors.IsForbidden(err), "got %v", err)
			} else {
				require.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}

func taskCancellationResponse(
	req *http.Request,
	cancel context.CancelFunc,
	code int,
) (*http.Response, error) {
	switch {
	case req.Method == http.MethodGet && path.Base(req.URL.Path) == "log":
		cancel()
		return nil, req.Context().Err()
	case req.Method == http.MethodPost && path.Base(req.URL.Path) == "cancel":
		body, err := io.ReadAll(req.Body)
		if err := errors.Join(err, req.Body.Close()); err != nil {
			return nil, err
		}
		if !bytes.Contains(body, []byte(`"taskId":"task"`)) {
			return nil, errors.New("cancel request did not name the observed task")
		}
		return taskTestResponse(code, string(body)), nil
	default:
		return nil, unexpectedTaskTestRequest(req)
	}
}

func unexpectedTaskTestRequest(req *http.Request) error {
	return fmt.Errorf("unexpected task request: %s %s", req.Method, req.URL.Path)
}

type recordingReporter struct {
	events []status.Event
}

func (r *recordingReporter) Report(e status.Event) {
	r.events = append(r.events, e)
}

func TestStatusSniffingWriter_ForwardsPlainLogLines(t *testing.T) {
	var next bytes.Buffer
	reporter := &recordingReporter{}
	w := newStatusSniffingWriter(&next, reporter)

	_, err := w.Write([]byte("hello\nworld\n"))
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if got := next.String(); got != "hello\nworld\n" {
		t.Errorf("next = %q, want %q", got, "hello\nworld\n")
	}
	if len(reporter.events) != 0 {
		t.Errorf("expected no status events, got %d", len(reporter.events))
	}
}

func TestStatusSniffingWriter_ExtractsStatusLines(t *testing.T) {
	var next bytes.Buffer
	reporter := &recordingReporter{}
	w := newStatusSniffingWriter(&next, reporter)

	input := `before
{"kind":"status","schemaVersion":1,"phase":"building_image","state":"started"}
after
`
	if _, err := w.Write([]byte(input)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if got := next.String(); got != "before\nafter\n" {
		t.Errorf("next = %q, want %q", got, "before\nafter\n")
	}
	if len(reporter.events) != 1 {
		t.Fatalf("expected 1 status event, got %d", len(reporter.events))
	}
	e := reporter.events[0]
	if e.Phase != status.PhaseBuildingImage || e.State != status.StateStarted {
		t.Errorf("unexpected event: %+v", e)
	}
}

func TestStatusSniffingWriter_FlushesPartialLineOnClose(t *testing.T) {
	var next bytes.Buffer
	w := newStatusSniffingWriter(&next, &recordingReporter{})

	if _, err := w.Write([]byte("no newline yet")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if next.Len() != 0 {
		t.Errorf("expected nothing forwarded before close, got %q", next.String())
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if got := next.String(); got != "no newline yet" {
		t.Errorf("next = %q, want %q", got, "no newline yet")
	}
}

func TestStatusSniffingWriter_SplitAcrossWrites(t *testing.T) {
	var next bytes.Buffer
	reporter := &recordingReporter{}
	w := newStatusSniffingWriter(&next, reporter)

	if _, err := w.Write([]byte(`{"kind":"status","phase":"read`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := w.Write([]byte(`y","schemaVersion":1,"state":"succeeded"}` + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if next.Len() != 0 {
		t.Errorf("expected nothing forwarded, got %q", next.String())
	}
	if len(reporter.events) != 1 || reporter.events[0].Phase != status.PhaseReady {
		t.Errorf("unexpected events: %+v", reporter.events)
	}
}

func TestStatusSniffingWriterBoundsUnterminatedLine(t *testing.T) {
	var next bytes.Buffer
	w := newStatusSniffingWriter(&next, &recordingReporter{})
	input := bytes.Repeat([]byte{'x'}, maxStatusLineBytes+1)
	if _, err := w.Write(input); err != nil {
		t.Fatalf("write: %v", err)
	}
	if w.buf.Len() != 0 {
		t.Fatalf("buffer retained %d bytes after limit, want 0", w.buf.Len())
	}
	if next.Len() != len(input) {
		t.Fatalf("forwarded %d bytes, want %d", next.Len(), len(input))
	}
}
