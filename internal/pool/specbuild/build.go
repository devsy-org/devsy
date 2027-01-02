package specbuild

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

type Request struct {
	WorkspaceRoot, SourceDir, Ref, DevcontainerPath string
	Home, RuntimeDir, TmpDir                        string
	// ReadConfig reads a bounded file from the pinned source, not the working tree.
	// The reader must resolve links within that source and refuse links out of it.
	ReadConfig func(name string, maxBytes int64) ([]byte, error)
	// ContainerWorkspaceFolder overrides the resolved devcontainer workspaceFolder.
	// When neither is set, Prepare uses /workspaces/<canonical source directory name>.
	// Only ASCII letters, digits, dots, underscores and hyphens are allowed in path elements.
	// Invalid folders, including unsafe defaults, are refused without sanitizing.
	ContainerWorkspaceFolder string
	Env                      map[string]string
	Egress                   *provider.EgressSpec
	Limits                   poolconfig.ResourceLimits
	Warn                     func(string)
}

type ImageRequest struct {
	SourceDir, Ref, Image string
	ConfigPath            string
	WorkspaceFolder       string
	Config                *config.DevContainerConfig
}

type ImageInfo struct {
	ID         string
	Metadata   json.RawMessage
	ExecPrefix []string
}

type ImageResolver interface {
	Resolve(context.Context, ImageRequest) (ImageInfo, error)
}

// Built holds a spec checked by Prepare. Its zero value is invalid.
type Built struct {
	spec       provider.Spec
	execPrefix []string
}

func Prebuilt(spec provider.Spec, execPrefix []string) Built {
	spec.Egress = cloneEgress(spec.Egress)
	return Built{spec: spec, execPrefix: slices.Clone(execPrefix)}
}

func (b Built) WorkspaceFolder() string { return b.spec.WorkspaceFolder }

func (b Built) WithRoutes(routes []egress.Route) Built {
	b.spec.Egress = cloneEgress(b.spec.Egress)
	if b.spec.Egress != nil {
		b.spec.Egress.Routes = slices.Clone(routes)
	}
	return b
}

func (b Built) ExecPrefix() []string {
	return slices.Clone(b.execPrefix)
}

// Spec returns the prepared spec and reports whether Prepare produced it.
func (b Built) Spec() (provider.Spec, bool) {
	spec := b.spec
	spec.Egress = cloneEgress(spec.Egress)
	return spec, spec.Image != ""
}

func cloneEgress(spec *provider.EgressSpec) *provider.EgressSpec {
	if spec == nil {
		return nil
	}
	out := *spec
	out.Routes = slices.Clone(spec.Routes)
	out.Config.AlwaysDeny = slices.Clone(spec.Config.AlwaysDeny)
	out.Config.Egress.Allow = slices.Clone(spec.Config.Egress.Allow)
	for i := range out.Config.Egress.Allow {
		out.Config.Egress.Allow[i].Ports = slices.Clone(spec.Config.Egress.Allow[i].Ports)
	}
	return &out
}

var imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Prepare checks the run before the caller admits it with Engine.RunWithSpec.
// On any error, the caller must return the refusal without calling the engine.
func Prepare(ctx context.Context, req Request, images ImageResolver) (Built, error) {
	image, err := sourceConfig(req)
	if err != nil {
		return Built{}, err
	}
	return imageSpec(ctx, req, image, images)
}

func CheckSource(req Request) error {
	_, err := sourceConfig(req)
	return err
}

func sourceConfig(req Request) (ImageRequest, error) {
	source, policy, err := pathPolicy(req)
	if err != nil {
		return ImageRequest{}, err
	}
	req.SourceDir = source
	req.DevcontainerPath = configPath(req)
	raw, err := loadConfig(req, source)
	if err != nil {
		return ImageRequest{}, err
	}
	d, err := checkedConfig(req, raw, policy)
	if err != nil {
		return ImageRequest{}, err
	}
	if err := supported(d, req.Warn); err != nil {
		return ImageRequest{}, err
	}
	d.WorkspaceFolder = workspaceFolder(req, d.WorkspaceFolder)
	if !validWorkspaceFolder(d.WorkspaceFolder) {
		return ImageRequest{}, refusedWorkspaceFolder()
	}
	if d.Image == "" && d.GetDockerfile() == "" {
		return ImageRequest{}, refused("image")
	}
	return ImageRequest{
		SourceDir: source, Ref: req.Ref, Image: d.Image,
		ConfigPath:      filepath.Join(source, req.DevcontainerPath),
		WorkspaceFolder: d.WorkspaceFolder, Config: &d,
	}, nil
}

const (
	defaultConfigPath = ".devcontainer/devcontainer.json"
	rootConfigPath    = ".devcontainer.json"
)

func configPath(req Request) string {
	if req.DevcontainerPath != "" {
		return req.DevcontainerPath
	}
	if req.ReadConfig == nil && !exists(filepath.Join(req.SourceDir, defaultConfigPath)) &&
		exists(filepath.Join(req.SourceDir, rootConfigPath)) {
		return rootConfigPath
	}
	return defaultConfigPath
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

func loadConfig(req Request, source string) (document, error) {
	if req.ReadConfig != nil {
		return (&loader{readConfig: req.ReadConfig}).load(req.DevcontainerPath)
	}
	return load(source, req.DevcontainerPath)
}

func checkedConfig(
	req Request,
	raw document,
	policy spawnpolicy.Settings,
) (config.DevContainerConfig, error) {
	var none config.DevContainerConfig
	if _, err := checkContained(req, raw, policy); err != nil {
		return none, err
	}
	folder := req.ContainerWorkspaceFolder
	if folder == "" {
		folder, _ = raw[fieldWorkspaceFolder].(string)
		if strings.Contains(folder, "${localWorkspaceFolder}") {
			return none, refusedWorkspaceFolder()
		}
	}
	if folder == "" {
		folder = defaultWorkspaceFolder(req.SourceDir)
	}
	sub := config.SubstitutionContext{
		LocalWorkspaceFolder:     req.SourceDir,
		ContainerWorkspaceFolder: folder,
		Env:                      req.Env,
	}
	if strings.Contains(folder, "${localWorkspaceFolderBasename}") {
		sub.ContainerWorkspaceFolder = strings.ReplaceAll(
			folder, "${localWorkspaceFolderBasename}", filepath.Base(req.SourceDir))
	}
	var resolved document
	if config.Substitute(&sub, raw, &resolved) != nil {
		return none, refused("config")
	}
	return checkContained(req, resolved, policy)
}

func imageSpec(
	ctx context.Context,
	req Request,
	image ImageRequest,
	images ImageResolver,
) (Built, error) {
	if images == nil {
		return Built{}, refused("image")
	}
	info, err := images.Resolve(ctx, image)
	if err != nil {
		return Built{}, fmt.Errorf("build pool workspace image: %w", err)
	}
	if !imageID.MatchString(info.ID) {
		return Built{}, refused("image")
	}
	if len(info.Metadata) != 0 {
		return Built{}, refused("image.metadata")
	}
	return Built{execPrefix: slices.Clone(info.ExecPrefix), spec: provider.Spec{
		Image: info.ID, WorkspaceFolder: image.WorkspaceFolder, Egress: cloneEgress(req.Egress),
		Limits: req.Limits, LocalImagesOnly: true,
	}}, nil
}

func pathPolicy(req Request) (string, spawnpolicy.Settings, error) {
	root, err := filepath.EvalSymlinks(req.WorkspaceRoot)
	if err != nil || !filepath.IsAbs(root) {
		return "", spawnpolicy.Settings{}, refused("workspaceRoot")
	}
	source, err := filepath.EvalSymlinks(req.SourceDir)
	rel, relErr := filepath.Rel(root, source)
	if err != nil || relErr != nil || !filepath.IsLocal(rel) {
		return "", spawnpolicy.Settings{}, refused("sourceDir")
	}
	host, err := hostPaths(req)
	if err != nil {
		return "", spawnpolicy.Settings{}, err
	}
	return source, spawnpolicy.Settings{HostPaths: host, ResolvePath: filepath.EvalSymlinks}, nil
}

func hostPaths(req Request) (*spawnpolicy.HostPaths, error) {
	home, err := filepath.EvalSymlinks(req.Home)
	if err != nil || !filepath.IsAbs(home) {
		return nil, refused("home")
	}
	runtimeDir, err := resolvedDir(req.RuntimeDir, "runtimeDir")
	if err != nil {
		return nil, err
	}
	tmpDir, err := resolvedDir(req.TmpDir, "tmpDir")
	if err != nil {
		return nil, err
	}
	return &spawnpolicy.HostPaths{
		OS: runtime.GOOS, Home: home, RuntimeDir: runtimeDir, TmpDir: tmpDir,
	}, nil
}

// resolvedDir leaves an unset directory empty, so the policy treats it as absent.
func resolvedDir(dir, field string) (string, error) {
	if dir == "" {
		return "", nil
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(resolved) {
		return "", refused(field)
	}
	return resolved, nil
}
