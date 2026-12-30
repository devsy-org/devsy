package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	devsyhttp "github.com/devsy-org/devsy/internal/http"
	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

type BinarySource interface {
	GetBinary(ctx context.Context, arch string) (io.ReadCloser, error)
	SourceName() string
}

type BinaryManager struct {
	sources   []BinarySource
	workspace bool
}

func NewBinaryManager(downloadURL string) (*BinaryManager, error) {
	cachePath, err := config.DefaultPathManager().AgentCacheDir()
	if err != nil {
		return nil, fmt.Errorf("agent cache dir: %w", err)
	}

	cache := &BinaryCache{BaseDir: cachePath}

	expectedVersion := versionFromDownloadURL(downloadURL)

	return &BinaryManager{
		sources: []BinarySource{
			&EnvPathSource{EnvVar: config.EnvAgentBinary},
			&InjectSource{},
			&FileCacheSource{Cache: cache, ExpectedVersion: expectedVersion},
			&HTTPDownloadSource{BaseURL: downloadURL, Cache: cache, Version: expectedVersion},
		},
	}, nil
}

func NewWorkspaceAgentBinaryManager(downloadURL string) (*BinaryManager, error) {
	full, err := NewBinaryManager(downloadURL)
	if err != nil {
		return nil, err
	}

	sources := []BinarySource{
		&EnvPathSource{EnvVar: config.EnvWorkspaceAgentBinary}, full.sources[0], &SiblingSource{},
	}
	if hasWorkspaceAgentDownload(downloadURL) {
		downloads, err := workspaceAgentDownloadSources(downloadURL)
		if err != nil {
			return nil, err
		}
		sources = append(sources, downloads...)
	}
	return &BinaryManager{workspace: true, sources: append(sources, full.sources[1:]...)}, nil
}

func workspaceAgentDownloadSources(downloadURL string) ([]BinarySource, error) {
	cachePath, err := config.DefaultPathManager().AgentCacheDir()
	if err != nil {
		return nil, fmt.Errorf("agent cache dir: %w", err)
	}

	cache := &BinaryCache{BaseDir: cachePath, Name: config.WorkspaceAgentName}
	expectedVersion := versionFromDownloadURL(downloadURL)

	var sources []BinarySource
	if expectedVersion != "" {
		sources = append(sources, &FileCacheSource{Cache: cache, ExpectedVersion: expectedVersion})
	}
	return append(sources, &HTTPDownloadSource{
		BaseURL: downloadURL,
		Cache:   cache,
		Version: expectedVersion,
		Name:    config.WorkspaceAgentName,
	}), nil
}

type SiblingSource struct {
	Dir string
}

func (s *SiblingSource) GetBinary(_ context.Context, arch string) (io.ReadCloser, error) {
	dir := s.Dir
	if dir == "" {
		executable, err := os.Executable()
		if err != nil {
			return nil, err
		}
		dir = filepath.Dir(executable)
	}
	path := filepath.Join(dir, config.WorkspaceAgentFileName(arch))
	return os.Open(path) // #nosec G304 -- next to the running program
}

func (s *SiblingSource) SourceName() string {
	return "agent next to the devsy program"
}

func hasWorkspaceAgentDownload(downloadURL string) bool {
	return version.GetVersion() != version.DevVersion ||
		os.Getenv(config.EnvAgentURL) != "" ||
		(downloadURL != "" && downloadURL != config.DefaultAgentDownloadURL())
}

func WorkspaceAgentDownloadURLs(baseURL, arch string) ([]string, error) {
	full, err := AgentDownloadURL(baseURL, arch)
	if err != nil || !hasWorkspaceAgentDownload(baseURL) {
		return []string{full}, err
	}
	slim, err := url.JoinPath(baseURL, config.WorkspaceAgentFileName(arch))
	if err != nil {
		return nil, err
	}
	return []string{slim, full}, nil
}

// EnvPathSource injects an agent binary from a local path named by an
// environment variable, taking precedence over the built-in sources so an
// offline host can supply the Linux binary. The operator must match its arch.
type EnvPathSource struct {
	EnvVar string
}

func (s *EnvPathSource) GetBinary(_ context.Context, _ string) (io.ReadCloser, error) {
	path := strings.TrimSpace(os.Getenv(s.EnvVar))
	if path == "" {
		return nil, fmt.Errorf("no agent binary path set in %s", s.EnvVar)
	}
	return os.Open(path) // #nosec G304 G703 -- operator-provided local agent binary
}

func (s *EnvPathSource) SourceName() string {
	return "local path override (" + s.EnvVar + ")"
}

func versionFromDownloadURL(downloadURL string) string {
	parts := strings.Split(strings.TrimRight(downloadURL, "/"), "/")
	if len(parts) == 0 {
		return ""
	}
	last := parts[len(parts)-1]
	if strings.HasPrefix(last, "v") {
		return last
	}
	return ""
}

func (m *BinaryManager) AcquireBinary(ctx context.Context, arch string) (io.ReadCloser, error) {
	for _, source := range m.sources {
		binary, err := source.GetBinary(ctx, arch)
		if err == nil {
			log.Debugf("acquired binary from %s", source.SourceName())
			return binary, nil
		}
		log.Debugf("source %s unavailable, trying next: %v", source.SourceName(), err)
	}
	return nil, ErrBinaryNotFound
}

// HasLocalOverride returns true when the host can supply a local Linux binary
// for the given arch.
func (m *BinaryManager) HasLocalOverride(arch string) bool {
	return m.HasPathOverride() || runtime.GOOS == osLinux && runtime.GOARCH == arch
}

func (m *BinaryManager) HasPathOverride() bool {
	return strings.TrimSpace(os.Getenv(config.EnvAgentBinary)) != "" ||
		m.workspace && workspaceBinarySet()
}

func workspaceBinarySet() bool {
	return strings.TrimSpace(os.Getenv(config.EnvWorkspaceAgentBinary)) != ""
}

type BinaryCache struct {
	BaseDir string
	Name    string
}

func (c *BinaryCache) Get(arch string) (io.ReadCloser, error) {
	return os.Open(c.pathFor(arch))
}

func (c *BinaryCache) Set(arch string, data io.Reader) error {
	return c.atomicWrite(c.pathFor(arch), data)
}

func (c *BinaryCache) WriteVersion(arch, ver string) {
	_ = os.WriteFile(c.versionPathFor(arch), []byte(ver), 0o600) // #nosec G306
}

func (c *BinaryCache) ReadVersion(arch string) string {
	data, err := os.ReadFile(c.versionPathFor(arch))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (c *BinaryCache) pathFor(arch string) string {
	name := c.Name
	if name == "" {
		name = config.BinaryName
	}
	return filepath.Join(c.BaseDir, name+"-"+osLinux+"-"+arch)
}

func (c *BinaryCache) versionPathFor(arch string) string {
	return c.pathFor(arch) + ".version"
}

func (c *BinaryCache) atomicWrite(path string, data io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil { // #nosec G301
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(path), config.BinaryName+"-*.tmp")
	if err != nil {
		return err
	}
	temp := file.Name()

	if _, err := io.Copy(file, data); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return err
	}

	if err := file.Chmod(0o755); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return err
	}

	if err := file.Close(); err != nil {
		_ = os.Remove(temp)
		return err
	}

	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

type InjectSource struct{}

func (s *InjectSource) GetBinary(ctx context.Context, arch string) (io.ReadCloser, error) {
	if runtime.GOOS != osLinux {
		return nil, fmt.Errorf(
			"%w: host OS %q cannot supply a linux binary for the container",
			ErrArchMismatch,
			runtime.GOOS,
		)
	}
	if runtime.GOARCH != arch {
		return nil, fmt.Errorf(
			"%w: host GOARCH %q does not match container arch %q",
			ErrArchMismatch,
			runtime.GOARCH,
			arch,
		)
	}
	return s.openCurrentExecutable()
}

func (s *InjectSource) SourceName() string {
	return "local executable"
}

func (s *InjectSource) openCurrentExecutable() (io.ReadCloser, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.Open(path) // #nosec G304
}

type FileCacheSource struct {
	Cache           *BinaryCache
	ExpectedVersion string
}

func (s *FileCacheSource) GetBinary(ctx context.Context, arch string) (io.ReadCloser, error) {
	if s.ExpectedVersion != "" {
		cached := s.Cache.ReadVersion(arch)
		if cached != s.ExpectedVersion {
			return nil, fmt.Errorf(
				"cache version %q does not match expected %q",
				cached, s.ExpectedVersion,
			)
		}
	}
	return s.Cache.Get(arch)
}

func (s *FileCacheSource) SourceName() string {
	return "local cache"
}

type HTTPDownloadSource struct {
	BaseURL string
	Cache   *BinaryCache
	Version string
	Name    string
}

func (s *HTTPDownloadSource) GetBinary(ctx context.Context, arch string) (io.ReadCloser, error) {
	downloadURL, err := s.buildDownloadURL(arch)
	if err != nil {
		return nil, err
	}

	if s.Name != "" {
		return s.downloadWhole(ctx, arch, downloadURL)
	}

	resp, err := s.downloadFile(ctx, downloadURL)
	if err != nil {
		return nil, err
	}

	if s.Cache != nil {
		return s.cacheAndReturn(arch, resp.Body)
	}

	return resp.Body, nil
}

func (s *HTTPDownloadSource) SourceName() string {
	return "http download"
}

// AgentDownloadURL returns the URL to download the linux agent binary for
// arch from baseURL, matching the naming HTTPDownloadSource resolves for the
// host-side binary manager.
func AgentDownloadURL(baseURL, arch string) (string, error) {
	binaryName := strings.Join([]string{config.BinaryName, osLinux, arch}, "-")
	downloadURL, err := url.JoinPath(baseURL, binaryName)
	if err != nil {
		return "", fmt.Errorf("failed to construct download URL: %w", err)
	}
	return downloadURL, nil
}

var optionalDownloadResponseTimeout = 15 * time.Second

func (s *HTTPDownloadSource) downloadWhole(
	ctx context.Context,
	arch, downloadURL string,
) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	deadline := time.AfterFunc(optionalDownloadResponseTimeout, cancel)

	resp, err := s.downloadFile(ctx, downloadURL)
	deadline.Stop()
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if err := s.Cache.Set(arch, resp.Body); err != nil {
		return nil, fmt.Errorf("store downloaded agent: %w", err)
	}
	if s.Version != "" {
		s.Cache.WriteVersion(arch, s.Version)
	}
	return s.Cache.Get(arch)
}

func (s *HTTPDownloadSource) buildDownloadURL(arch string) (string, error) {
	if s.Name != "" {
		return url.JoinPath(s.BaseURL, config.WorkspaceAgentFileName(arch))
	}
	return AgentDownloadURL(s.BaseURL, arch)
}

func (s *HTTPDownloadSource) downloadFile(
	ctx context.Context,
	downloadURL string,
) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := devsyhttp.GetHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to download binary: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("bad status: %s", resp.Status)
	}

	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "text/html") {
		_ = resp.Body.Close()
		return nil, fmt.Errorf(
			"received HTML instead of binary from %s (check if the download URL is correct)",
			downloadURL,
		)
	}

	return resp, nil
}

// cacheAndReturn streams the binary to the caller while simultaneously caching it.
// The caller MUST fully read or close the returned reader to avoid goroutine leaks.
func (s *HTTPDownloadSource) cacheAndReturn(
	arch string,
	body io.ReadCloser,
) (io.ReadCloser, error) {
	pr, pw := io.Pipe()

	go func() {
		var streamErr error
		defer func() {
			_ = body.Close()
			if streamErr != nil {
				_ = pw.CloseWithError(streamErr)
			} else {
				_ = pw.Close()
			}
		}()

		streamErr = s.streamAndCache(arch, body, pw)
	}()

	return pr, nil
}

func (s *HTTPDownloadSource) streamAndCache(
	arch string,
	body io.ReadCloser,
	pw *io.PipeWriter,
) error {
	cachePath := s.Cache.pathFor(arch)
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o750); err != nil { // #nosec G301
		// Cache directory creation failed; fall back to direct streaming
		if _, copyErr := io.Copy(pw, body); copyErr != nil {
			return fmt.Errorf("mkdir failed (%v), fallback copy failed: %w", err, copyErr)
		}
		return nil
	}

	file, err := os.CreateTemp(filepath.Dir(cachePath), config.BinaryName+"-agent-*.tmp")
	if err != nil {
		_, copyErr := io.Copy(pw, body)
		return copyErr
	}
	tmpPath := file.Name()

	success := false
	closed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := s.writeToFile(file, body, pw); err != nil {
		return err
	}

	closeErr := file.Close()
	closed = true
	if closeErr != nil {
		return closeErr
	}

	success = s.finalizeCache(arch, tmpPath, cachePath)
	return nil
}

func (s *HTTPDownloadSource) finalizeCache(arch, tmpPath, cachePath string) bool {
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return false
	}
	if s.Version != "" && s.Cache != nil {
		s.Cache.WriteVersion(arch, s.Version)
	}
	return true
}

func (s *HTTPDownloadSource) writeToFile(
	file *os.File,
	body io.ReadCloser,
	pw *io.PipeWriter,
) error {
	mw := io.MultiWriter(file, pw)
	if _, err := io.Copy(mw, body); err != nil {
		return err
	}

	if err := file.Chmod(0o755); err != nil {
		return err
	}

	return file.Sync()
}
