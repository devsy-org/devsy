package goal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"time"
)

type Target interface {
	Name() string
	Preview(ctx context.Context, release string, output buildOutput) (string, error)
	Promote(ctx context.Context, release string) (string, error)
	Rollback(ctx context.Context) error
	Remove(ctx context.Context, release string) error
	Close()
}

const headerTimeout = 10 * time.Second

type localTarget struct {
	root     string
	servers  map[string]*http.Server
	previous string
	hadLive  bool
	promoted string
}

func newLocalTarget(root string) (*localTarget, error) {
	if err := os.MkdirAll(filepath.Join(root, "releases"), 0o750); err != nil {
		return nil, err
	}
	return &localTarget{root: root, servers: map[string]*http.Server{}}, nil
}

func (t *localTarget) Name() string { return "local folder " + t.root }

func liveHandler(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			http.Error(w, "nothing is deployed", http.StatusServiceUnavailable)
			return
		}
		name := filepath.Join(resolved, filepath.FromSlash(path.Clean("/"+r.URL.Path)))
		//nolint:gosec // the path is cleaned and stays inside the release folder
		info, err := os.Stat(name)
		if err == nil && info.IsDir() {
			name = filepath.Join(name, "index.html")
			info, err = os.Stat(name) //nolint:gosec // as above
		}
		if err != nil {
			http.NotFound(w, r)
			return
		}
		//nolint:gosec // the path is cleaned and stays inside the release folder
		file, err := os.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer func() { _ = file.Close() }()
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, name, info.ModTime(), file)
	})
}

func (t *localTarget) Preview(
	ctx context.Context,
	release string,
	output buildOutput,
) (string, error) {
	dest := t.releaseDir(release)
	if err := os.RemoveAll(dest); err != nil {
		return "", err
	}
	if err := output.copyTo(dest); err != nil {
		return "", err
	}
	return t.serve(ctx, release, dest)
}

func (t *localTarget) Promote(ctx context.Context, release string) (string, error) {
	if _, err := os.Stat(t.releaseDir(release)); err != nil {
		return "", fmt.Errorf("release %s was never previewed: %w", release, err)
	}
	previous, err := os.Readlink(t.livePath())
	t.hadLive = err == nil
	t.previous = previous
	t.promoted = filepath.Join("releases", release)
	if err := t.point(t.promoted); err != nil {
		t.promoted = ""
		return "", err
	}
	address, err := t.serve(ctx, "live", t.livePath())
	if err == nil {
		return address, nil
	}
	if undoErr := t.Rollback(ctx); undoErr != nil {
		return "", &uncertainError{cause: errors.Join(err, undoErr)}
	}
	return "", err
}

func (t *localTarget) Rollback(_ context.Context) error {
	if t.promoted == "" {
		return nil
	}
	if live, _ := os.Readlink(t.livePath()); live != t.promoted {
		return fmt.Errorf(
			"another run made %s live since, so the earlier release was not put back",
			live,
		)
	}
	t.promoted = ""
	if !t.hadLive {
		return os.Remove(t.livePath())
	}
	if t.previous == "" {
		return errors.New("no earlier release is recorded")
	}
	return t.point(t.previous)
}

func (t *localTarget) Remove(_ context.Context, release string) error {
	if server, ok := t.servers[release]; ok {
		_ = server.Close()
		delete(t.servers, release)
	}
	live, _ := os.Readlink(t.livePath())
	if live == filepath.Join("releases", release) {
		return nil
	}
	return os.RemoveAll(t.releaseDir(release))
}

func (t *localTarget) Close() {
	for _, server := range t.servers {
		_ = server.Close()
	}
}

func (t *localTarget) releaseDir(release string) string {
	return filepath.Join(t.root, "releases", release)
}

func (t *localTarget) livePath() string { return filepath.Join(t.root, "live") }

func (t *localTarget) serve(ctx context.Context, key, dir string) (string, error) {
	var config net.ListenConfig
	listener, err := config.Listen(context.WithoutCancel(ctx), "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	server := &http.Server{
		Handler:           liveHandler(dir),
		ReadHeaderTimeout: headerTimeout,
	}
	if old, ok := t.servers[key]; ok {
		_ = old.Close()
	}
	t.servers[key] = server
	go func() { _ = server.Serve(listener) }()
	return "http://" + listener.Addr().String(), nil
}

func (t *localTarget) point(to string) error {
	tmp := t.livePath() + ".next"
	_ = os.Remove(tmp)
	if err := os.Symlink(to, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, t.livePath())
}

type commandTarget struct {
	commands  DeployCommands
	workDir   string
	outputDir string
	logDir    string
}

func (t *commandTarget) Name() string { return "project deploy commands" }

func (t *commandTarget) Preview(
	ctx context.Context,
	release string,
	output buildOutput,
) (string, error) {
	dir, err := os.MkdirTemp(t.outputDir, "preview-")
	if err != nil {
		return "", err
	}
	if err := output.copyTo(dir); err != nil {
		return "", err
	}
	return t.run(
		ctx,
		deployStep{name: "preview", run: t.commands.Preview, release: release, dir: dir},
	)
}

type buildOutput struct {
	checkout string
	folder   string
}

func (l *loop) output(dir string) buildOutput {
	return buildOutput{checkout: dir, folder: l.contract.Output}
}

func (o buildOutput) open() (*os.Root, error) {
	if !filepath.IsLocal(o.folder) {
		return nil, fmt.Errorf("build output %q must be inside the checkout", o.folder)
	}
	checkout, err := os.OpenRoot(o.checkout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = checkout.Close() }()
	output, err := checkout.OpenRoot(o.folder)
	if err != nil {
		return nil, fmt.Errorf(
			"build output %q must be a folder inside the checkout: %w",
			o.folder,
			err,
		)
	}
	return output, nil
}

func (o buildOutput) problem() string {
	output, err := o.open()
	if err != nil {
		return err.Error()
	}
	_ = output.Close()
	return ""
}

func (o buildOutput) copyTo(dir string) error {
	root, err := o.open()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return copyRoot(root.FS(), dir)
}

type uncertainError struct{ cause error }

func (e *uncertainError) Error() string { return e.cause.Error() }

func (e *uncertainError) Unwrap() error { return e.cause }

func (t *commandTarget) Promote(ctx context.Context, release string) (string, error) {
	address, err := t.run(
		ctx,
		deployStep{name: "promote", run: t.commands.Promote, release: release},
	)
	if err != nil {
		return "", &uncertainError{cause: err}
	}
	return address, nil
}

func (t *commandTarget) Rollback(ctx context.Context) error {
	_, err := t.run(
		ctx,
		deployStep{name: "rollback", run: t.commands.Rollback, release: "previous"},
	)
	return err
}

func (t *commandTarget) Remove(ctx context.Context, release string) error {
	if t.commands.Remove == "" {
		return nil
	}
	_, err := t.run(ctx, deployStep{name: "remove", run: t.commands.Remove, release: release})
	return err
}

func (t *commandTarget) Close() {}

type deployStep struct {
	name    string
	run     string
	release string
	dir     string
}

func (t *commandTarget) run(ctx context.Context, step deployStep) (string, error) {
	if step.run == "" {
		return "", fmt.Errorf("the contract has no %s command", step.name)
	}
	res, err := runShell(ctx, command{
		dir: t.workDir, run: step.run, timeout: commandTimeout,
		env:     []string{"DEVSY_RELEASE=" + step.release, "DEVSY_RELEASE_DIR=" + step.dir},
		logPath: filepath.Join(t.logDir, "deploy-"+step.name+"-"+step.release+".log"),
	})
	if err != nil {
		return "", err
	}
	if res.Exit != 0 {
		return "", fmt.Errorf("%s exited %d: %s", step.name, res.Exit, res.lastLine())
	}
	return res.lastLine(), nil
}
