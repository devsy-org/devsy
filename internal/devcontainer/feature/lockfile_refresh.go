package feature

import (
	"context"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func RefreshLockfile(
	ctx context.Context,
	cfg *config.DevContainerConfig,
	refresh func(featureID string) bool,
) error {
	path := LockfilePath(cfg.Origin)
	if path == "" {
		return nil
	}
	loaded, err := ReadLockfile(path)
	if err != nil {
		return err
	}

	lock := &lockfileState{loaded: loaded, entries: map[string]LockedFeature{}}
	if err := repin(ctx, cfg, loaded, refresh); err != nil {
		return err
	}

	processor := &featureProcessor{
		devContainerConfig: cfg,
		lock:               lock,
		ctx:                ctx,
		skipSecrets:        true,
	}
	userFeatures, err := getUserFeatures(ctx, processor, cfg)
	if err != nil {
		return err
	}
	if _, err := resolveDependencies(processor, userFeatures); err != nil {
		return fmt.Errorf("resolve dependencies: %w", err)
	}

	return lock.commit(cfg, lockfileMode{write: true})
}

func repin(
	ctx context.Context,
	cfg *config.DevContainerConfig,
	lf *Lockfile,
	refresh func(featureID string) bool,
) error {
	ids := map[string]bool{}
	for id := range cfg.Features {
		ids[id] = true
	}
	for id := range lf.Features {
		ids[id] = true
	}

	for id := range ids {
		if !IsOCIFeatureID(id) || !refresh(id) {
			continue
		}
		entry, err := resolveRegistryPin(ctx, id)
		if err != nil {
			return fmt.Errorf("resolve feature %s: %w", id, err)
		}
		lf.Features[id] = entry
	}
	return nil
}

func IsOCIFeatureID(id string) bool {
	for _, prefix := range []string{"./", "../", "http://", "https://"} {
		if strings.HasPrefix(id, prefix) {
			return false
		}
	}
	return true
}

func resolveRegistryPin(ctx context.Context, id string) (LockedFeature, error) {
	ref, err := name.ParseReference(id)
	if err != nil {
		return LockedFeature{}, err
	}
	var digest string
	err = retryOCIPull(func() error {
		desc, getErr := remote.Get(ref,
			remote.WithContext(ctx),
			remote.WithAuthFromKeychain(authn.DefaultKeychain))
		if getErr != nil {
			return getErr
		}
		digest = desc.Digest.String()
		return nil
	})
	if err != nil {
		return LockedFeature{}, image.SanitizeRegistryError(err)
	}
	return LockedFeature{
		Resolved:  ociResolvedReference(ref, digest),
		Integrity: digest,
	}, nil
}
