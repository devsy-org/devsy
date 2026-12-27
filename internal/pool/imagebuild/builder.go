package imagebuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/devcontainer/feature"
	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

const (
	cleanupTimeout = time.Minute
	dockerBuild    = "build"
)

type Docker interface {
	Output(ctx context.Context, args ...string) ([]byte, error)
	Stream(ctx context.Context, args ...string) error
}

type CLI struct{ Log io.Writer }

func (c CLI) Output(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "docker", args...).Output() // #nosec G204 -- fixed binary.
}

func (c CLI) Stream(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...) // #nosec G204 -- fixed binary.
	cmd.Stdout, cmd.Stderr = c.Log, c.Log
	return cmd.Run()
}

type Builder struct {
	Docker Docker
	Pool   string
	Dir    string
	Warn   func(string)
}

type buildPlan struct {
	req      specbuild.ImageRequest
	conf     config.DevContainerConfig
	sub      config.SubstitutionContext
	base     string
	built    []string
	metadata *config.ImageMetadataConfig
}

func (b Builder) Resolve(
	ctx context.Context,
	req specbuild.ImageRequest,
) (specbuild.ImageInfo, error) {
	if req.Config == nil {
		return specbuild.ImageInfo{}, errors.New("no devcontainer config to build")
	}
	plan := &buildPlan{req: req, conf: *config.CloneDevContainerConfig(req.Config)}
	plan.conf.Origin = req.ConfigPath
	plan.sub = config.SubstitutionContext{
		DevContainerID:           "devsy-pool-" + b.Pool,
		LocalWorkspaceFolder:     req.SourceDir,
		ContainerWorkspaceFolder: req.WorkspaceFolder,
	}
	defer b.publishTags(ctx, plan)
	for _, step := range []func(context.Context, *buildPlan) error{b.buildBase, b.addFeatures} {
		if err := step(ctx, plan); err != nil {
			return specbuild.ImageInfo{}, err
		}
	}
	return b.finish(ctx, plan)
}

const workspaceStage = "workspace"

func (b Builder) tag(stage string) string {
	return "devsy-pool/" + b.Pool + ":" + stage
}

func (b Builder) ownTag(p *buildPlan, stage string) string {
	sum := sha256.Sum256([]byte(b.Dir))
	p.built = append(p.built, stage)
	return b.tag(stage) + "-" + hex.EncodeToString(sum[:])[:12]
}

func (b Builder) publishTags(ctx context.Context, p *buildPlan) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	sum := sha256.Sum256([]byte(b.Dir))
	for _, stage := range p.built {
		own := b.tag(stage) + "-" + hex.EncodeToString(sum[:])[:12]
		if _, err := b.Docker.Output(ctx, "image", "tag", own, b.tag(stage)); err != nil {
			b.warn("could not publish the image tag " + b.tag(stage))
			if stage == workspaceStage {
				continue
			}
		}
		if _, err := b.Docker.Output(ctx, "image", "rm", own); err != nil {
			b.warn("could not remove the temporary image tag " + own)
		}
	}
}

func (b Builder) buildBase(ctx context.Context, p *buildPlan) error {
	dockerfile := p.conf.GetDockerfile()
	if dockerfile == "" {
		p.base = p.conf.Image
		return b.ensureImage(ctx, p.base)
	}
	file := filepath.Join(filepath.Dir(p.req.ConfigPath), dockerfile)
	contextDir := config.GetContextPath(&p.conf)
	for _, name := range []string{file, contextDir} {
		if err := checkInside(p.req.SourceDir, name); err != nil {
			return err
		}
	}
	p.base = b.ownTag(p, "base")
	args := []string{dockerBuild, "--tag", p.base, "--file", file}
	if target := p.conf.GetTarget(); target != "" {
		args = append(args, "--target", target)
	}
	args = appendBuildArgs(args, p.conf.GetArgs())
	if err := b.Docker.Stream(ctx, append(args, contextDir)...); err != nil {
		return fmt.Errorf("build devcontainer Dockerfile: %w", err)
	}
	return nil
}

func checkInside(root, name string) error {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return fmt.Errorf("resolve devcontainer build path: %w", err)
	}
	rel, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonBuild, Field: "build"}
	}
	return nil
}

func appendBuildArgs(args []string, buildArgs map[string]string) []string {
	pairs := config.ObjectToList(buildArgs)
	slices.Sort(pairs)
	for _, pair := range pairs {
		args = append(args, "--build-arg", pair)
	}
	return args
}

func (b Builder) ensureImage(ctx context.Context, image string) error {
	if err := provider.CheckImage(image); err != nil {
		return err
	}
	if _, err := b.Docker.Output(ctx, "image", "inspect", "--", image); err == nil {
		return nil
	}
	if err := b.Docker.Stream(ctx, "pull", "--", image); err != nil {
		return fmt.Errorf("pull devcontainer image: %w", err)
	}
	return nil
}

func (b Builder) inspect(ctx context.Context, image string) (*config.ImageDetails, error) {
	raw, err := b.Docker.Output(ctx, "image", "inspect", "--", image)
	if err != nil {
		return nil, fmt.Errorf("inspect image: %w", err)
	}
	var details []config.ImageDetails
	if err := json.Unmarshal(raw, &details); err != nil || len(details) != 1 {
		return nil, errors.New("docker image inspect returned unexpected output")
	}
	return &details[0], nil
}

var imageUser = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(:[A-Za-z0-9_][A-Za-z0-9_.-]*)?$`)

func (b Builder) addFeatures(ctx context.Context, p *buildPlan) error {
	details, err := b.inspect(ctx, p.base)
	if err != nil {
		return err
	}
	meta, err := metadata.GetImageMetadata(details, &p.sub)
	if err != nil {
		return fmt.Errorf("read image metadata: %w", err)
	}
	user := details.Config.User
	if user == "" {
		user = "root"
	}
	if !imageUser.MatchString(user) {
		return errors.New("base image user has an unsupported name")
	}
	featureDir := filepath.Join(b.Dir, "features")
	if err := os.MkdirAll(featureDir, 0o750); err != nil {
		return err
	}
	conf := *config.CloneDevContainerConfig(&p.conf)
	conf.Origin = p.conf.Origin
	conf.Context = featureDir
	_, lockErr := os.Stat(feature.LockfilePath(conf.Origin))
	info, err := feature.GetExtendedBuildInfo(&feature.ExtendedBuildParams{
		ExecutionContext: ctx,
		Ctx:              &p.sub,
		ImageBuildInfo: &config.ImageBuildInfo{
			ImageDetails: details, User: user, Metadata: meta,
		},
		Target:             p.base,
		DevContainerConfig: &config.SubstitutedConfig{Config: &conf, Raw: &conf},
		FrozenLockfile:     lockErr == nil,
		NoLockfile:         lockErr != nil,
	})
	if err != nil {
		return fmt.Errorf("resolve devcontainer features: %w", err)
	}
	p.metadata = info.MetadataConfig
	if info.FeaturesBuildInfo == nil {
		return nil
	}
	return b.buildFeatures(ctx, p, info.FeaturesBuildInfo)
}

func (b Builder) buildFeatures(ctx context.Context, p *buildPlan, info *feature.BuildInfo) error {
	dockerfile := filepath.Join(b.Dir, "Dockerfile.features")
	content := strings.TrimSpace(info.DockerfilePrefixContent) + "\n" + info.DockerfileContent
	if err := os.WriteFile(dockerfile, []byte(content), 0o600); err != nil {
		return err
	}
	p.base = b.ownTag(p, "features")
	args := []string{
		dockerBuild, "--tag", p.base, "--file", dockerfile, "--target", info.OverrideTarget,
	}
	args = appendBuildArgs(args, info.BuildArgs)
	contextDir := filepath.Dir(info.FeaturesFolder)
	if err := b.Docker.Stream(ctx, append(args, contextDir)...); err != nil {
		return fmt.Errorf("build devcontainer features: %w", err)
	}
	return nil
}

func (b Builder) warn(message string) {
	if b.Warn != nil {
		b.Warn(message)
	}
}
