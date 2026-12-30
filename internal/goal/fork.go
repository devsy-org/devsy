package goal

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/internal/batch"
)

func (w WorkspaceAccess) Fork(ctx context.Context, source, folder, commit string) error {
	const sha1Size, sha256Size = 40, 64
	if (len(commit) != sha1Size && len(commit) != sha256Size) || !batch.IsObject(commit) {
		return errors.New("require a full lowercase Git commit ID")
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		return fmt.Errorf("create a new checkout folder: %w", err)
	}
	format := "sha1"
	if len(commit) == sha256Size {
		format = "sha256"
	}
	if err := w.checkoutFork(
		ctx,
		source,
		folder,
		forkCommit{id: commit, format: format},
	); err != nil {
		return errors.Join(err, os.RemoveAll(folder))
	}
	return nil
}

type forkCommit struct {
	id     string
	format string
}

func (w WorkspaceAccess) checkoutFork(
	ctx context.Context,
	source, folder string,
	commit forkCommit,
) error {
	if _, err := isolatedGit(
		ctx,
		folder,
		nil,
		"init",
		"--quiet",
		"--template=",
		"--object-format="+commit.format,
	); err != nil {
		return err
	}
	head, err := w.head(ctx, folder, source)
	if err != nil {
		return err
	}
	if head != commit.id {
		return fmt.Errorf("workspace HEAD is %s, not the requested commit %s", head, commit.id)
	}
	_, err = isolatedGit(ctx, folder, nil, "checkout", "--quiet", "-b", "fork", head, "--")
	return err
}
