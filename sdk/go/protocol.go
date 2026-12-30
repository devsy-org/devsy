package devsy

import (
	"bytes"
	"encoding/json"
	"io"
)

const (
	envelopeMarker = `{"kind":"`
	maxHeld        = 64 << 10
	maxTail        = 4 << 10
)

type envelope struct {
	Kind                  string `json:"kind"`
	Code                  string `json:"code"`
	Message               string `json:"message"`
	Hint                  string `json:"hint"`
	ContainerID           string `json:"containerId"`
	RemoteUser            string `json:"remoteUser"`
	RemoteWorkspaceFolder string `json:"remoteWorkspaceFolder"`
	RunID                 string `json:"runId"`
}

type envelopeFilter struct {
	out     io.Writer
	held    []byte
	recent  []byte
	outFail error
}

func (f *envelopeFilter) Write(p []byte) (int, error) {
	f.held = append(f.held, p...)
	keep := heldFrom(f.held)
	if len(f.held)-keep > maxHeld {
		keep = len(f.held)
	}
	f.forward(f.held[:keep])
	f.held = append(f.held[:0], f.held[keep:]...)
	return len(p), f.outFail
}

func heldFrom(data []byte) int {
	if i := bytes.LastIndex(data, []byte(envelopeMarker)); i >= 0 {
		return i
	}
	for n := min(len(envelopeMarker)-1, len(data)); n > 0; n-- {
		if bytes.HasSuffix(data, []byte(envelopeMarker[:n])) {
			return len(data) - n
		}
	}
	return len(data)
}

func (f *envelopeFilter) forward(p []byte) {
	f.recent = append(f.recent, p...)
	if len(f.recent) > maxTail {
		f.recent = f.recent[len(f.recent)-maxTail:]
	}
	if f.out != nil && len(p) > 0 && f.outFail == nil {
		_, f.outFail = f.out.Write(p)
	}
}

func (f *envelopeFilter) finish() *envelope {
	var env envelope
	line := bytes.TrimSpace(f.held)
	if json.Unmarshal(line, &env) == nil && (env.Kind == "error" || env.Kind == "result") {
		f.held = nil
		if env.Kind == "result" {
			return nil
		}
		return &env
	}
	f.forward(f.held)
	f.held = nil
	return nil
}

func (f *envelopeFilter) tail() string {
	return string(f.recent)
}
