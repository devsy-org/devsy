package goal

import (
	"context"
	"path/filepath"
)

func (l *loop) stageCheckout(ctx context.Context, dir, commit, mode string) error {
	if l.captureRepo == "" {
		capture := filepath.Join(l.work, "capture.git")
		if _, err := isolatedGit(ctx, l.work, nil, "clone", "--bare", "--shared", "--quiet",
			"--template=", "--", l.task.Source, capture); err != nil {
			return err
		}
		l.captureRepo = capture
	}
	if _, err := l.captureGit(ctx, dir, "read-tree", commit); err != nil {
		return err
	}
	_, err := l.captureGit(ctx, dir, "add", mode, "--", ".")
	return err
}

func (l *loop) captureGit(ctx context.Context, dir string, args ...string) (string, error) {
	env := []string{
		"GIT_DIR=" + l.captureRepo,
		"GIT_WORK_TREE=" + dir,
		"GIT_INDEX_FILE=" + dir + ".index",
	}
	return gitOutput(isolatedGitCommand(ctx, dir, env, args...))
}
