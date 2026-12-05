package pool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/egress/sidecar"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/provider/docker"
	"github.com/devsy-org/devsy/pkg/pool/spawnpolicy"
	"github.com/devsy-org/devsy/pkg/pool/specbuild"
)

type localRunOptions struct{ checkout, sidecar string }

type localPreparer struct {
	input  specbuild.Request
	images localImages
}

var (
	pinnedCommit = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)
	localImageID = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

func (o localRunOptions) preparer(
	pool *poolconfig.Pool, query docker.Runner,
) (func(context.Context, string) (specbuild.Built, error), error) {
	if o.checkout == "" && o.sidecar == "" {
		return nil, nil
	}
	if o.checkout == "" || o.sidecar == "" {
		return nil, errors.New(
			"local runs require --local-checkout and --local-sidecar-image together",
		)
	}
	spec := pool.Spec
	if !pinnedCommit.MatchString(spec.Source.Ref) || len(spec.Credentials) != 0 {
		return nil, errors.New(
			"local runs require a full spec.source.ref commit and no pool credentials",
		)
	}
	input, err := o.inputs(spec)
	if err != nil {
		return nil, err
	}
	return (localPreparer{input: input, images: localImages{query}}).prepare, nil
}

func (o localRunOptions) inputs(spec poolconfig.Spec) (specbuild.Request, error) {
	dir, err := filepath.Abs(o.checkout)
	if err != nil {
		return specbuild.Request{}, errors.New("could not resolve local checkout")
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return specbuild.Request{}, errors.New("could not resolve local checkout")
	}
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
		WorkspaceRoot:    dir,
		SourceDir:        dir,
		DevcontainerPath: spec.Source.DevcontainerPath,
		Ref:              spec.Source.Ref,
		Home:             home,
		RuntimeDir:       os.Getenv("XDG_RUNTIME_DIR"),
		TmpDir:           os.TempDir(),
		Egress:           &provider.EgressSpec{Image: o.sidecar, Config: cfg},
		Limits:           limits,
	}, nil
}

func (p localPreparer) prepare(ctx context.Context, ref string) (specbuild.Built, error) {
	input := p.input
	if ref != "" && ref != input.Ref {
		return specbuild.Built{}, refuseLocal("ref")
	}
	if err := checkCheckout(ctx, input.SourceDir, input.Ref); err != nil {
		return specbuild.Built{}, err
	}
	info, err := p.images.inspect(ctx, input.Egress.Image)
	if err != nil {
		return specbuild.Built{}, refuseLocal("sidecar image")
	}
	egress := *input.Egress
	egress.Image = info.ID
	input.Egress = &egress
	input.ReadConfig = (pinnedConfig{ctx: ctx, dir: input.SourceDir, commit: input.Ref}).read
	return specbuild.Prepare(ctx, input, p.images)
}

func checkCheckout(ctx context.Context, dir, pin string) error {
	head, err := gitCheckout(
		dir,
		exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel", "HEAD^{commit}"),
	)
	if err != nil || strings.TrimSuffix(string(head), "\n") != dir+"\n"+pin {
		return refuseLocal("pinned checkout")
	}
	status, err := gitCheckout(dir, exec.CommandContext(ctx, "git",
		"-c", "core.fsmonitor=false", "-c", "submodule.recurse=false",
		"status", "--porcelain=v1", "--ignored=matching", "--ignore-submodules=none",
	))
	if err != nil || len(status) != 0 {
		return refuseLocal("clean checkout")
	}
	return nil
}

func gitCheckout(dir string, git *exec.Cmd) ([]byte, error) {
	setCheckoutEnv(dir, git)
	return git.Output()
}

func setCheckoutEnv(dir string, git *exec.Cmd) {
	git.Dir = dir
	git.Env = slices.DeleteFunc(git.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "GIT_")
	})
	git.Env = append(git.Env, "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1",
		"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1")
}

type localImages struct{ docker.Runner }

func (i localImages) Resolve(
	ctx context.Context,
	req specbuild.ImageRequest,
) (specbuild.ImageInfo, error) {
	return i.inspect(ctx, req.Image)
}

func (i localImages) inspect(ctx context.Context, image string) (specbuild.ImageInfo, error) {
	if err := provider.CheckImage(image); err != nil {
		return specbuild.ImageInfo{}, err
	}
	// Docker omits Labels for unlabeled images.
	const format = `{"id":{{json .Id}},"labels":{{json (index .Config "Labels")}}}`
	raw, err := i.Run(ctx, "image", "inspect", "--format", format, "--", image)
	var result struct {
		ID     string
		Labels map[string]json.RawMessage
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || !localImageID.MatchString(result.ID) {
		return specbuild.ImageInfo{}, refuseLocal("preloaded image")
	}
	return specbuild.ImageInfo{ID: result.ID, Metadata: result.Labels["devcontainer.metadata"]}, nil
}

func refuseLocal(field string) error {
	return &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: field}
}
