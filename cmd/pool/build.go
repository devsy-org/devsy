package pool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/pool/imagebuild"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/distribution/reference"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

type buildOptions struct {
	file, push string
	local      localRunOptions
}

func newBuildCmd() *cobra.Command {
	var opts buildOptions
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build a pool's images and push them for a Kubernetes pool",
		Long: "Build the workspace, egress proxy and controller images of a pool with the local Docker daemon,\n" +
			"push them to a registry and print the spec.provider block that uses them.\n\n" +
			"The workspace image holds the checkout, so push it to a private registry.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return buildAndPush(cmd.Context(), opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&opts.file, names.File, "f", "pool.yaml", "Path to the pool file")
	cmd.Flags().StringVar(&opts.push, "push", "",
		"Image repository to push to, such as registry.example.com/team/pool")
	cmd.Flags().StringVar(&opts.local.checkout, "local-checkout", "",
		"Clone this local repository in place of spec.source.repo")
	_ = cmd.MarkFlagRequired("push")
	return cmd
}

func buildAndPush(ctx context.Context, opts buildOptions, out, log io.Writer) error {
	if !isRepository(opts.push) {
		return errors.New("--push must be an image repository without a tag or digest")
	}
	pool, root, err := buildPool(opts.file)
	if err != nil {
		return err
	}
	opts.local.docker = imagebuild.CLI{Log: log}
	built, commit, err := opts.local.build(ctx, prepareRequest{pool: pool, root: root, log: log})
	if err != nil {
		return err
	}
	controller, err := controllerImage(
		ctx,
		opts.local.docker,
		prepareRequest{pool: pool, root: root},
	)
	if err != nil {
		return err
	}
	images := publisher{docker: opts.local.docker, repository: opts.push}
	return images.publish(ctx, builtPool{built, commit, controller}, out)
}

func isRepository(name string) bool {
	ref, err := reference.ParseNormalizedNamed(name)
	return err == nil && reference.IsNameOnly(ref)
}

func buildPool(file string) (*poolconfig.Pool, string, error) {
	pool, err := loadPool(file)
	if err != nil {
		return nil, "", err
	}
	root, err := poolRoot()
	if err != nil {
		return nil, "", err
	}
	return pool, root, os.MkdirAll(root, 0o700)
}

func controllerImage(
	ctx context.Context, docker imagebuild.Docker, req prepareRequest,
) (string, error) {
	dir, err := buildDir(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	binary, err := os.Executable()
	if err != nil {
		return "", err
	}
	builder := imagebuild.Builder{Docker: docker, Pool: req.pool.Metadata.Name, Dir: dir}
	return builder.Controller(ctx, binary)
}

type publisher struct {
	docker     imagebuild.Docker
	repository string
}

type builtPool struct {
	built      specbuild.Built
	commit     string
	controller string
}

func (images publisher) publish(ctx context.Context, pool builtPool, out io.Writer) error {
	spec, _ := pool.built.Spec()
	workspace, err := images.push(ctx, spec.Image, "workspace")
	if err != nil {
		return err
	}
	proxy, err := images.push(ctx, spec.Egress.Image, "proxy")
	if err != nil {
		return err
	}
	controller, err := images.push(ctx, pool.controller, "controller")
	if err != nil {
		return err
	}
	return writeProvider(out, map[string]string{
		optionController: controller,
		optionImage:      workspace, optionSidecar: proxy,
		optionFolder: pool.built.WorkspaceFolder(), optionCommit: pool.commit,
	})
}

func writeProvider(out io.Writer, options map[string]string) error {
	data, err := yaml.Marshal(map[string]poolconfig.Provider{
		"provider": {Name: kubernetesName, Options: options},
	})
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}

func (images publisher) push(ctx context.Context, id, role string) (string, error) {
	_, hash, ok := strings.Cut(id, ":")
	if !ok || len(hash) < 12 {
		return "", fmt.Errorf("unexpected %s image ID", role)
	}
	tag := images.repository + ":" + role + "-" + hash[:12]
	if err := images.docker.Stream(ctx, "tag", id, tag); err != nil {
		return "", fmt.Errorf("tag %s image: %w", role, err)
	}
	if err := images.docker.Stream(ctx, "push", tag); err != nil {
		return "", fmt.Errorf("push %s image: %w", role, err)
	}
	raw, err := images.docker.Output(ctx, "image", "inspect",
		"--format", "{{range .RepoDigests}}{{println .}}{{end}}", "--", tag)
	if err != nil {
		return "", fmt.Errorf("inspect %s image: %w", role, err)
	}
	if digest, ok := digestFor(images.repository, string(raw)); ok {
		return digest, nil
	}
	return "", fmt.Errorf("the registry reported no digest for the %s image", role)
}

func digestFor(repository, digests string) (string, bool) {
	want, err := reference.ParseNormalizedNamed(repository)
	if err != nil {
		return "", false
	}
	for digest := range strings.FieldsSeq(digests) {
		got, err := reference.ParseNormalizedNamed(digest)
		if err == nil && got.Name() == reference.TrimNamed(want).Name() {
			return digest, true
		}
	}
	return "", false
}
