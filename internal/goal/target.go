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
	Preview(ctx context.Context, release, dir string) (string, error)
	Promote(ctx context.Context, release string) (string, error)
	Rollback(ctx context.Context) error
	Remove(ctx context.Context, release string) error
	Close()
}

type localTarget struct {
	root     string
	servers  map[string]*http.Server
	previous string
	hadLive  bool
}

func newLocalTarget(root string) (*localTarget, error) {
	if err := os.MkdirAll(filepath.Join(root, "releases"), 0o755); err != nil {
		return nil, err
	}
	return &localTarget{root: root, servers: map[string]*http.Server{}}, nil
}

func (t *localTarget) Name() string { return "local folder " + t.root }

func (t *localTarget) releaseDir(release string) string {
	return filepath.Join(t.root, "releases", release)
}

func (t *localTarget) livePath() string { return filepath.Join(t.root, "live") }

func (t *localTarget) serve(key, dir string) (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	server := &http.Server{
		Handler:           liveHandler(dir),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if old, ok := t.servers[key]; ok {
		_ = old.Close()
	}
	t.servers[key] = server
	go func() { _ = server.Serve(listener) }()
	return "http://" + listener.Addr().String(), nil
}

func liveHandler(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			http.Error(w, "nothing is deployed", http.StatusServiceUnavailable)
			return
		}
		name := filepath.Join(resolved, filepath.FromSlash(path.Clean("/"+r.URL.Path)))
		info, err := os.Stat(name)
		if err == nil && info.IsDir() {
			name = filepath.Join(name, "index.html")
			info, err = os.Stat(name)
		}
		if err != nil {
			http.NotFound(w, r)
			return
		}
		file, err := os.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, name, info.ModTime(), file)
	})
}

func (t *localTarget) Preview(_ context.Context, release, dir string) (string, error) {
	dest := t.releaseDir(release)
	if err := os.RemoveAll(dest); err != nil {
		return "", err
	}
	if err := copyTree(dir, dest); err != nil {
		return "", err
	}
	return t.serve(release, dest)
}

func (t *localTarget) Promote(_ context.Context, release string) (string, error) {
	if _, err := os.Stat(t.releaseDir(release)); err != nil {
		return "", fmt.Errorf("release %s was never previewed: %w", release, err)
	}
	previous, err := os.Readlink(t.livePath())
	t.hadLive = err == nil
	t.previous = previous
	if err := t.point(filepath.Join("releases", release)); err != nil {
		return "", err
	}
	return t.serve("live", t.livePath())
}

func (t *localTarget) point(to string) error {
	tmp := t.livePath() + ".next"
	_ = os.Remove(tmp)
	if err := os.Symlink(to, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, t.livePath())
}

func (t *localTarget) Rollback(_ context.Context) error {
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

type commandTarget struct {
	commands DeployCommands
	workDir  string
	logDir   string
}

func (t *commandTarget) Name() string { return "project deploy commands" }

func (t *commandTarget) run(ctx context.Context, step, command, release, dir string) (string, error) {
	if command == "" {
		return "", fmt.Errorf("the contract has no %s command", step)
	}
	env := []string{"DEVSY_RELEASE=" + release, "DEVSY_RELEASE_DIR=" + dir}
	logPath := filepath.Join(t.logDir, "deploy-"+step+"-"+release+".log")
	res, err := runShell(ctx, t.workDir, env, command, logPath, 10*time.Minute)
	if err != nil {
		return "", err
	}
	if res.Exit != 0 {
		return "", fmt.Errorf("%s exited %d: %s", step, res.Exit, res.lastLine())
	}
	return res.lastLine(), nil
}

func (t *commandTarget) Preview(ctx context.Context, release, dir string) (string, error) {
	return t.run(ctx, "preview", t.commands.Preview, release, dir)
}

func (t *commandTarget) Promote(ctx context.Context, release string) (string, error) {
	return t.run(ctx, "promote", t.commands.Promote, release, "")
}

func (t *commandTarget) Rollback(ctx context.Context) error {
	_, err := t.run(ctx, "rollback", t.commands.Rollback, "previous", "")
	return err
}

func (t *commandTarget) Remove(ctx context.Context, release string) error {
	if t.commands.Remove == "" {
		return nil
	}
	_, err := t.run(ctx, "remove", t.commands.Remove, release, "")
	return err
}

func (t *commandTarget) Close() {}
