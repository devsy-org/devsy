package workspace

import (
	"bytes"
	"encoding/json"
	"io"
	"os"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
)

// logTailer streams a detached worker's captured stdout/stderr as it's written.
type logTailer struct {
	path      string
	file      *os.File
	buf       []byte
	statusOut io.Writer
	emitted   map[taskOperation]status.State
}

type taskOperation struct {
	id    string
	phase string
	step  string
}

func (t *logTailer) recordStatus(event status.Event) {
	if event.OperationID == "" {
		return
	}
	if t.emitted == nil {
		t.emitted = make(map[taskOperation]status.State)
	}
	key := taskOperation{event.OperationID, string(event.Phase), event.Step}
	t.emitted[key] = event.State
}

func (t *logTailer) coversSnapshot(current *task.State) bool {
	key := taskOperation{current.OperationID, current.Phase, current.Step}
	state, ok := t.emitted[key]
	return ok && (state != status.StateStarted || !current.Status.Terminal())
}

func newLogTailer(taskID string) *logTailer {
	path, err := config.DefaultPathManager().ProcessStreamsFile(task.WorkerProcessName(taskID))
	if err != nil {
		return &logTailer{}
	}
	return &logTailer{path: path}
}

// poll emits any output appended since the last call. Safe to call before
// the worker has created its streams file; it just retries next time.
func (t *logTailer) poll(w io.Writer) {
	if t.path == "" {
		return
	}
	if t.file == nil {
		f, err := os.Open(t.path) // #nosec G304 -- path derived from our own task ID
		if err != nil {
			return
		}
		t.file = f
	}

	buf := make([]byte, 32*1024)
	for {
		n, err := t.file.Read(buf)
		if n > 0 {
			t.emit(w, buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// flush polls one last time and emits any trailing partial line, then
// releases the file handle. Call once the task has reached a terminal state.
func (t *logTailer) flush(w io.Writer) {
	t.poll(w)
	t.path = ""
	if len(t.buf) > 0 {
		t.writeLine(w, t.buf)
		t.buf = nil
	}
	if t.file != nil {
		_ = t.file.Close()
		t.file = nil
	}
}

func (t *logTailer) emit(w io.Writer, chunk []byte) {
	t.buf = append(t.buf, chunk...)
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			return
		}
		line := t.buf[:i]
		t.buf = t.buf[i+1:]
		t.writeLine(w, line)
	}
}

func (t *logTailer) writeLine(w io.Writer, line []byte) {
	if t.statusOut != nil {
		if event, ok := devcconfig.ParseStatusLine(string(line)); ok {
			_ = devcconfig.WriteStatusJSON(t.statusOut, event)
			t.recordStatus(event)
			return
		}
	}
	if isEnvelopeLine(line) {
		return
	}
	_, _ = w.Write(line)
	_, _ = w.Write([]byte("\n"))
}

func isEnvelopeLine(line []byte) bool {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var probe struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return false
	}
	switch probe.Kind {
	case devcconfig.KindStatus, devcconfig.KindResult, devcconfig.KindError, devcconfig.KindTask:
		return true
	default:
		return false
	}
}
