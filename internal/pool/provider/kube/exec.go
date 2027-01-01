package kube

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/devsy-org/devsy/internal/pool/provider"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

func (p *Provider) runningJob(ctx context.Context, pool, id string) (string, error) {
	pod, err := p.getPod(ctx, objectName(id, ""))
	if apierrors.IsNotFound(err) {
		return "", provider.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if pod.Labels[provider.LabelPool] != pool || pod.Labels[provider.LabelSession] != id {
		return "", provider.ErrNotFound
	}
	if pod.Status.Phase != corev1.PodRunning {
		return "", provider.ErrNotRunning
	}
	return pod.Name, nil
}

func (p *Provider) Exec(
	ctx context.Context, pool, id string, req provider.ExecRequest,
) (provider.ExecResult, error) {
	if err := checkSession(ctx, pool, id); err != nil {
		return provider.ExecResult{}, err
	}
	argv, err := execArgv(req)
	if err != nil {
		return provider.ExecResult{}, err
	}
	pod, err := p.runningJob(ctx, pool, id)
	if err != nil {
		return provider.ExecResult{}, err
	}
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if !req.UseContextDeadline {
		runCtx, cancel = context.WithTimeout(ctx, provider.ClampExecTimeout(req.Timeout))
	}
	defer cancel()
	var mu sync.Mutex
	out := &capture{name: "stdout", max: provider.ClampExecOutputCap(req.MaxStdout)}
	errOut := &capture{name: "stderr", max: provider.ClampExecOutputCap(req.MaxStderr)}
	out.mu, errOut.mu, out.emit, errOut.emit = &mu, &mu, req.Output, req.Output
	streams := Streams{Out: out, Err: errOut}
	if req.Stdin != nil {
		streams.In = bytes.NewReader(req.Stdin)
	}
	code, err := p.cfg.Transport.Stream(runCtx, pod, argv, streams)
	result := provider.ExecResult{
		ExitCode: code,
		Stdout:   out.data, StdoutTruncated: out.truncated,
		Stderr: errOut.data, StderrTruncated: errOut.truncated,
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return provider.ExecResult{}, ctxErr
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		result.TimedOut, result.ExitCode = true, 0
		return result, nil
	}
	return result, err
}

func execArgv(req provider.ExecRequest) ([]string, error) {
	if err := provider.CheckExec(req); err != nil {
		return nil, err
	}
	if len(req.Env) == 0 && len(req.Unset) == 0 {
		return slices.Clone(req.Argv), nil
	}
	if strings.ContainsRune(req.Argv[0], '=') {
		return nil, provider.ErrInvalidExec
	}
	argv := []string{"env"}
	for _, name := range req.Unset {
		argv = append(argv, "-u", name)
	}
	for _, name := range slices.Sorted(maps.Keys(req.Env)) {
		if !slices.Contains(req.Unset, name) {
			argv = append(argv, name+"="+req.Env[name])
		}
	}
	return append(argv, req.Argv...), nil
}

type capture struct {
	mu        *sync.Mutex
	name      string
	max       int
	data      []byte
	truncated bool
	emit      func(string, []byte)
}

func (c *capture) Write(chunk []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = append(c.data, chunk...)
	if over := len(c.data) - c.max; over > 0 {
		c.truncated = true
		c.data = append(c.data[:0], c.data[over:]...)
	}
	if c.emit != nil && len(chunk) != 0 {
		c.emit(c.name, slices.Clone(chunk))
	}
	return len(chunk), nil
}

func (p *Provider) ExportWorkspace(
	ctx context.Context, w provider.Workspace, consume func(io.Reader) error,
) error {
	if err := checkSession(ctx, w.Pool, w.Session); err != nil {
		return err
	}
	pod, err := p.runningJob(ctx, w.Pool, w.Session)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	archive, out := io.Pipe()
	errOut := &capture{mu: &sync.Mutex{}, max: provider.DefaultExecOutputCap}
	done := make(chan error, 1)
	go func() {
		code, err := p.cfg.Transport.Stream(ctx, pod, []string{
			"tar", "-C", path.Dir(w.Folder), "-cf", "-", "--", path.Base(w.Folder),
		}, Streams{Out: out, Err: errOut})
		if err == nil && code != 0 {
			err = fmt.Errorf("tar exited %d: %s", code, strings.TrimSpace(string(errOut.data)))
		}
		out.CloseWithError(err)
		done <- err
	}()
	err = consume(archive)
	if err == nil {
		_, err = io.Copy(io.Discard, archive)
	}
	if err != nil {
		cancel()
		_ = archive.CloseWithError(err)
	}
	if streamErr := <-done; err == nil {
		err = streamErr
	}
	return err
}
