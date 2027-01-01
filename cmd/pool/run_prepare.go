package pool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/imagebuild"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
)

type localRunOptions struct {
	checkout, sidecar string
	docker            imagebuild.Docker
}

type prepareRun func(context.Context, string) (specbuild.Built, error)

func prepareLocalRuns(
	ctx context.Context, o localRunOptions, req prepareRequest,
) (prepareRun, error) {
	if os.Geteuid() == 0 {
		return nil, errors.New("pool jobs cannot run as root; " +
			"run `devsy pool up` as a user in the docker group")
	}
	return o.preparer(ctx, req)
}

type prepareRequest struct {
	pool *poolconfig.Pool
	root string
	log  io.Writer
}

func (o localRunOptions) preparer(ctx context.Context, req prepareRequest) (prepareRun, error) {
	built, commit, err := o.build(ctx, req)
	if err != nil {
		return nil, err
	}
	return preparedRun(built, commit), nil
}

func (o localRunOptions) build(
	ctx context.Context, req prepareRequest,
) (built specbuild.Built, commit string, err error) {
	spec := req.pool.Spec
	request, err := egressRequest(spec)
	if err != nil {
		return built, "", err
	}
	dir, err := buildDir(req)
	if err != nil {
		return built, "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	warn := func(message string) { _, _ = fmt.Fprintln(req.log, "warning:", message) }
	builder := imagebuild.Builder{
		Docker: o.docker, Pool: req.pool.Metadata.Name, Dir: dir, Warn: warn,
	}
	if builder.Docker == nil {
		builder.Docker = imagebuild.CLI{Log: req.log}
	}
	checkout, err := o.clone(ctx, spec, dir, req.log)
	if err != nil {
		return built, "", err
	}
	if request.Egress.Image, err = o.sidecarImage(ctx, builder); err != nil {
		return built, "", err
	}
	request.WorkspaceRoot, request.SourceDir = checkout.Dir, checkout.Dir
	request.Ref, request.Warn = checkout.Commit, warn
	built, err = specbuild.Prepare(ctx, request, builder)
	if err != nil {
		return built, "", err
	}
	_, _ = fmt.Fprintf(req.log, "pool workspace is ready at commit %s (%s)\n",
		checkout.Commit, o.commitSource(spec))
	return built, checkout.Commit, nil
}

func (o localRunOptions) commitSource(spec poolconfig.Spec) string {
	ref := imagebuild.Source{Repo: spec.Source.Repo, Ref: spec.Source.Ref}.RequestedRef()
	if o.checkout == "" {
		return ref + " of " + spec.Source.Repo
	}
	return ref + " of local checkout " + o.checkout
}

func (o localRunOptions) clone(
	ctx context.Context,
	spec poolconfig.Spec,
	dir string,
	log io.Writer,
) (imagebuild.Checkout, error) {
	source := imagebuild.Source{Repo: spec.Source.Repo, Ref: spec.Source.Ref, Local: o.checkout}
	parent := filepath.Join(dir, "source")
	if err := os.Mkdir(parent, 0o700); err != nil {
		return imagebuild.Checkout{}, err
	}
	parent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return imagebuild.Checkout{}, err
	}
	return source.Clone(ctx, parent, log)
}

func (o localRunOptions) sidecarImage(
	ctx context.Context,
	builder imagebuild.Builder,
) (string, error) {
	if o.sidecar != "" {
		if err := provider.CheckImage(o.sidecar); err != nil {
			return "", err
		}
		raw, err := builder.Docker.Output(
			ctx,
			"image",
			"inspect",
			"--format",
			"{{.Id}}",
			"--",
			o.sidecar,
		)
		if err != nil {
			return "", errors.New("--local-sidecar-image is not present on this Docker daemon")
		}
		return strings.TrimSpace(string(raw)), nil
	}
	binary, err := os.Executable()
	if err != nil {
		return "", err
	}
	return builder.Sidecar(ctx, binary)
}

func buildDir(req prepareRequest) (string, error) {
	parent := filepath.Join(req.root, ".build")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, req.pool.Metadata.Name+"-")
}

func egressRequest(spec poolconfig.Spec) (specbuild.Request, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return specbuild.Request{}, errors.New("could not resolve pool user home")
	}
	limits, err := poolconfig.LimitsFrom(spec.Workspace.Limits)
	if err != nil {
		return specbuild.Request{}, err
	}
	cfg := sidecar.Config{Version: sidecar.ConfigVersion, Egress: spec.Egress}
	if err := cfg.ValidateRulesAndLimits(); err != nil {
		return specbuild.Request{}, err
	}
	return specbuild.Request{
		DevcontainerPath: spec.Source.DevcontainerPath,
		Home:             home,
		RuntimeDir:       os.Getenv("XDG_RUNTIME_DIR"),
		TmpDir:           os.TempDir(),
		Egress:           &provider.EgressSpec{Config: cfg},
		Limits:           limits,
	}, nil
}

func preparedRun(built specbuild.Built, commit string) prepareRun {
	return func(_ context.Context, ref string) (specbuild.Built, error) {
		if ref != "" && ref != commit {
			return specbuild.Built{}, &spawnpolicy.Refusal{
				Reason: spawnpolicy.ReasonConfig, Field: "ref",
			}
		}
		return built, nil
	}
}
