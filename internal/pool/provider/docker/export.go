package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

type ArchiveRunner interface {
	RunArchive(ctx context.Context, consume func(io.Reader) error, args ...string) error
}

func (p *Provider) ExportWorkspace(
	ctx context.Context, w provider.Workspace, consume func(io.Reader) error,
) error {
	pool, sessionID := w.Pool, w.Session
	if err := checkPool(ctx, pool); err != nil {
		return err
	}
	root, err := p.poolRoot(pool)
	if err != nil {
		return err
	}
	if !session.OwnsID(pool, sessionID) {
		return provider.ErrInvalidSession
	}
	runner, ok := p.docker.(ArchiveRunner)
	if !ok {
		return errors.New("docker runner cannot export the workspace")
	}
	id, err := p.execWorkspace(ctx, scope{pool: pool, session: sessionID}, root)
	if err != nil {
		return err
	}
	return runner.RunArchive(ctx, consume, nounContainer, "cp", "--", id+":"+w.Folder, "-")
}

func (CLI) RunArchive(
	ctx context.Context, consume func(io.Reader) error, args ...string,
) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...) // #nosec G204 -- no shell is involved.
	cmd.WaitDelay = killWaitDelay
	errOut := &capped{max: maxStderr}
	cmd.Stderr = errOut
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	consumeErr := consume(out)
	if consumeErr == nil {
		_, consumeErr = io.Copy(io.Discard, out)
	}
	if consumeErr != nil {
		cancel()
		_ = cmd.Wait()
		return consumeErr
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("docker %s: %w: %s",
			command(args), err, strings.TrimSpace(string(errOut.Bytes())))
	}
	return nil
}
