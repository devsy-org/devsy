//go:build !windows

package docker

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/stretchr/testify/require"
)

// joinAfterProbeRunner attaches a foreign container once the probe container
// is gone, which is the window the pre-create network recheck covers.
type joinAfterProbeRunner struct {
	*onceRunner
	join  func()
	once  sync.Once
	armed atomic.Bool
}

func (r *joinAfterProbeRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if r.armed.Load() && len(args) > 1 && args[0] == kindNetwork && args[1] == verbInspect {
		r.once.Do(r.join)
	}
	out, err := r.onceRunner.Run(ctx, args...)
	if len(args) > 1 && args[0] == nounContainer && args[1] == "rm" {
		r.armed.Store(true)
	}
	return out, err
}

func TestRealEgressRefusesAForeignContainerOnTheSessionNetwork(t *testing.T) {
	cases := map[string]bool{
		"attached before start":    false,
		"attached after the probe": true,
	}
	for name, afterProbe := range cases {
		t.Run(name, func(t *testing.T) { assertRealForeignContainerRefused(t, afterProbe) })
	}
}

func assertRealForeignContainerRefused(t *testing.T, afterProbe bool) {
	t.Helper()
	sidecar := realSidecarImage(t)
	h := newRealDocker(t)
	events := newRealEventServer(t)
	wait := events.waitReady
	if !h.nativeLinux(t) {
		wait = readyImmediately
	}
	root := shortEgressDir(t)
	runner := &joinAfterProbeRunner{onceRunner: &onceRunner{h: h}, join: func() {}}
	p := newLocked(runner, WithStateDir(filepath.Join(root, "s")),
		WithLockDir(filepath.Join(root, "locks")), WithEgressReadiness(wait))
	spec := h.egressSession(t, p, realPool(t), sidecar)
	ln, release := realEgressSocket(t, spec)
	stop := events.serve(t, ln)
	ctx := t.Context()
	// A Spawn that times out can still land a container; the harness only
	// tracks creates that returned an ID.
	t.Cleanup(func() {
		bound, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = p.Reclaim(bound, spec.Pool, spec.Session)
	})
	require.NoError(t, p.Spawn(ctx, spec))

	network := realNetworkID(t, h, p, spec)
	var foreign string
	attach := func() {
		foreign = h.must(t, nounContainer, verbCreate, flagNetwork, network,
			"--", testImage, "sleep", "300")
		h.must(t, nounContainer, verbStart, "--", foreign)
	}
	if afterProbe {
		runner.join = attach
	} else {
		attach()
	}
	t.Cleanup(func() {
		if foreign != "" {
			_, _ = h.run(t, time.Minute, nounContainer, "rm", flagForce, "--", foreign)
		}
	})

	var verdicts []provider.PolicyVerdict
	err := p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts))
	require.NotEmpty(t, foreign, "the foreign container was never attached")
	require.ErrorIs(t, err, provider.ErrPolicyFailed)
	require.Contains(t, verdicts, provider.PolicyVerdict{
		Result: provider.PolicyFailed, Violations: []string{networkIdentityField},
	})
	workspace := resourcePrefix + spec.Session + "-workspace"
	require.Empty(
		t,
		h.must(t, nounContainer, "ls", "--all", "--quiet", "--filter", "name="+workspace),
	)

	h.must(t, nounContainer, "rm", flagForce, "--", foreign)
	foreign = ""
	stop()
	release()
	require.NoError(t, p.Reclaim(ctx, spec.Pool, spec.Session))
	h.requireClean(t)
}

func realNetworkID(t *testing.T, h *realDocker, p *Provider, spec provider.Spec) string {
	t.Helper()
	found, err := p.find(t.Context(), kinds[1:], scope{pool: spec.Pool, session: spec.Session})
	require.NoError(t, err)
	require.Len(t, found, 1)
	return found[0].UID
}
