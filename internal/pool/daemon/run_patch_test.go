package daemon

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type editingBackend struct {
	provider.Provider
	content string
}

func (b *editingBackend) Exec(
	context.Context, string, string, provider.ExecRequest,
) (provider.ExecResult, error) {
	b.content = "after\n"
	return provider.ExecResult{ExitCode: 3}, nil
}

func (b *editingBackend) ExportWorkspace(
	_ context.Context, _ provider.Workspace, consume func(io.Reader) error,
) error {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	header := &tar.Header{
		Name: "app/file", Mode: 0o644, Size: int64(len(b.content)), Typeflag: tar.TypeReg,
	}
	if err := w.WriteHeader(header); err != nil {
		return err
	}
	if _, err := w.Write([]byte(b.content)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return consume(&out)
}

func TestExecWithPatchReportsAgentChanges(t *testing.T) {
	var patch []byte
	var patchErr error
	req := request{patchDone: func(data []byte, err error) { patch, patchErr = data, err }}
	runner := engineRunner{
		backend: &editingBackend{content: "before\n"}, timeout: time.Minute,
		scratch: t.TempDir(),
	}
	result, err := runner.execWithPatch(context.Background(), "s", req, "/workspaces/app")
	require.NoError(t, err)
	require.NoError(t, patchErr)
	assert.Equal(t, 3, result.ExitCode)
	assert.Contains(t, string(patch), "-before\n+after\n")
}
