package daemon

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/devsy-org/devsy/internal/pool/changes"
	"github.com/devsy-org/devsy/internal/pool/provider"
)

const (
	framePatch      = "patch"
	framePatchError = "patch_error"
	exportTimeout   = 5 * time.Minute
)

type workspaceExporter interface {
	ExportWorkspace(context.Context, provider.Workspace, func(io.Reader) error) error
}

type patchJob struct {
	exporter  workspaceExporter
	recorder  *changes.Recorder
	workspace provider.Workspace
}

func (r engineRunner) startPatch(ctx context.Context, id, folder string) (*patchJob, error) {
	exporter, ok := r.backend.(workspaceExporter)
	if !ok || folder == "" {
		return nil, errors.New("this pool cannot export workspace changes")
	}
	recorder, err := changes.New(ctx, r.scratch)
	if err != nil {
		return nil, err
	}
	job := &patchJob{
		exporter: exporter, recorder: recorder,
		workspace: provider.Workspace{Pool: r.pool, Session: id, Folder: folder},
	}
	err = job.export(ctx, recorder.Base)
	if err != nil {
		return nil, errors.Join(err, recorder.Close())
	}
	return job, nil
}

func (j *patchJob) export(
	ctx context.Context, consume func(context.Context, io.Reader) error,
) error {
	ctx, cancel := context.WithTimeout(ctx, exportTimeout)
	defer cancel()
	return j.exporter.ExportWorkspace(ctx, j.workspace, func(archive io.Reader) error {
		return consume(ctx, archive)
	})
}

func (j *patchJob) finish(ctx context.Context) ([]byte, error) {
	var patch []byte
	err := j.export(ctx, func(ctx context.Context, archive io.Reader) error {
		var err error
		patch, err = j.recorder.Patch(ctx, archive)
		return err
	})
	return patch, errors.Join(err, j.recorder.Close())
}

func collectPatch(req *request, h *history) func() {
	send := func() {}
	if req.Patch {
		req.patchDone = func(data []byte, err error) { send = func() { h.patch(data, err) } }
	}
	return func() { send() }
}

func (h *history) patch(data []byte, err error) {
	if err != nil {
		h.add(frame{Type: framePatchError, Message: err.Error()})
		return
	}
	if len(data) == 0 {
		h.add(frame{Type: framePatch})
		return
	}
	for chunk := range slices.Chunk(data, maxOutputChunk) {
		h.add(frame{Type: framePatch, Data: chunk})
	}
}
