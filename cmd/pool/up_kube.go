package pool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	driver "github.com/devsy-org/devsy/internal/driver/kubernetes"
	"github.com/devsy-org/devsy/internal/pool/daemon"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/imagebuild"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/kube"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/devsy-org/devsy/internal/secrets"
)

const (
	kubernetesName = "kubernetes"

	optionImage      = "image"
	optionSidecar    = "sidecarImage"
	optionController = "controllerImage"
	optionFolder     = "workspaceFolder"
	optionCommit     = "commit"
	optionNamespace  = "namespace"
	optionContext    = "context"
	optionKubeconfig = "kubeconfig"
	optionRuntime    = "runtimeClassName"
	optionPullSecret = "pullSecret"
	optionSecretsDir = "secretsDir"
)

func runClusterPool(ctx context.Context, opts upOptions, pool *poolconfig.Pool) error {
	root, err := poolRoot()
	if err != nil {
		return err
	}
	cfg, err := clusterConfig(ctx, pool, root)
	if err != nil {
		return err
	}
	return opts.run(ctx, cfg)
}

func clusterConfig(
	ctx context.Context, pool *poolconfig.Pool, root string,
) (daemon.Config, error) {
	options := pool.Spec.Provider.Options
	cfg := daemon.Config{Pool: pool, Root: root}
	prepare, err := clusterPreparer(pool.Spec)
	if err != nil {
		return cfg, err
	}
	cfg.PrepareRun = prepare
	if cfg.Routes, err = mountedRoutes(ctx, pool, options[optionSecretsDir]); err != nil {
		return cfg, err
	}
	client, namespace, err := driver.NewClient(options[optionKubeconfig], options[optionContext])
	if err != nil {
		return cfg, err
	}
	if options[optionNamespace] != "" {
		namespace = options[optionNamespace]
	}
	cfg.NewBackend = func(lock *session.Lock, hub *channel.Hub) daemon.Backend {
		backend := kube.Config{
			Client: client.Client(), Transport: kube.NewTransport(client, namespace),
			Namespace: namespace, Ready: hub.Wait,
			StateDir:         filepath.Join(filepath.Dir(lock.Dir()), ".runtime"),
			RuntimeClassName: options[optionRuntime],
		}
		if secret := options[optionPullSecret]; secret != "" {
			backend.PullSecrets = []string{secret}
		}
		return kube.New(backend)
	}
	return cfg, nil
}

func clusterPreparer(spec poolconfig.Spec) (prepareRun, error) {
	options := spec.Provider.Options
	for _, required := range []string{optionImage, optionSidecar, optionFolder} {
		if options[required] == "" {
			return nil, fmt.Errorf(
				"spec.provider.options.%s is required; run `devsy pool build --push`", required)
		}
	}
	request, err := egressRequest(spec)
	if err != nil {
		return nil, err
	}
	built := request.Egress
	built.Image = options[optionSidecar]
	return preparedRun(specbuild.Prebuilt(providerSpec(
		options[optionImage], options[optionFolder], built, request.Limits,
	), imagebuild.RunPrefix()), options[optionCommit]), nil
}

func providerSpec(
	image, folder string, egressSpec *provider.EgressSpec, limits poolconfig.ResourceLimits,
) provider.Spec {
	return provider.Spec{
		Image: image, WorkspaceFolder: folder, Egress: egressSpec, Limits: limits,
	}
}

func mountedRoutes(
	ctx context.Context, pool *poolconfig.Pool, dir string,
) (map[string]egress.Route, error) {
	if len(pool.Spec.Credentials) == 0 {
		return map[string]egress.Route{}, nil
	}
	if dir == "" {
		return nil, errors.New("credentials need spec.provider.options.secretsDir")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open the pool secrets directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	return routesFrom(ctx, pool.Spec.Credentials, fileSecrets(root))
}

func fileSecrets(root *os.Root) secretResolver {
	return func(_ context.Context, ref secrets.SecretRef) (string, error) {
		data, err := root.ReadFile(ref.Name)
		return strings.TrimRight(string(data), "\r\n"), err
	}
}
