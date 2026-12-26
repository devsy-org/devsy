//go:build !windows

package docker

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/require"
)

// joinAfterProbeRunner attaches a foreign container once the probe container
// is gone, which is the window the pre-create network recheck covers. It also
// records which function issued the network inspect that triggered the attach,
// and every create of the workspace container, so a test can tell the recheck
// refused the start before anything was created.
type joinAfterProbeRunner struct {
	*onceRunner
	join      func()
	once      sync.Once
	armed     atomic.Bool
	mu        sync.Mutex
	workspace string
	creates   int
	trigger   []string
}

func (r *joinAfterProbeRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if r.armed.Load() && len(args) > 1 && args[0] == kindNetwork && args[1] == verbInspect {
		r.once.Do(func() {
			r.recordTrigger()
			r.join()
		})
	}
	r.countWorkspaceCreate(args)
	out, err := r.onceRunner.Run(ctx, args...)
	if len(args) > 1 && args[0] == nounContainer && args[1] == "rm" {
		r.armed.Store(true)
	}
	return out, err
}

func (r *joinAfterProbeRunner) recordTrigger() {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		frame, more := frames.Next()
		r.trigger = append(r.trigger, frame.Function)
		if !more {
			return
		}
	}
}

func (r *joinAfterProbeRunner) countWorkspaceCreate(args []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.workspace != "" && len(args) > 1 && args[0] == nounContainer &&
		args[1] == verbCreate && slices.Contains(args, r.workspace) {
		r.creates++
	}
}

func (r *joinAfterProbeRunner) expectWorkspace(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workspace = name
}

func (r *joinAfterProbeRunner) workspaceCreates() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.creates
}

func (r *joinAfterProbeRunner) triggeredBy(function string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.trigger, func(f string) bool {
		return strings.HasSuffix(f, function)
	})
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
	reclaimOnCleanup(t, p, spec)
	require.NoError(t, p.Spawn(ctx, spec))

	network := realNetworkID(t, p, spec)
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

	workspace := resourcePrefix + spec.Session + "-workspace"
	runner.expectWorkspace(workspace)
	var verdicts []provider.PolicyVerdict
	err := p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts))
	require.NotEmpty(t, foreign, "the foreign container was never attached")
	require.ErrorIs(t, err, provider.ErrPolicyFailed)
	require.Contains(t, verdicts, provider.PolicyVerdict{
		Result: provider.PolicyFailed, Violations: []string{networkIdentityField},
	})
	requireRefusedBeforeCreate(t, runner, afterProbe)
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

// reclaimOnCleanup covers a Spawn that times out but still lands a container;
// the harness only tracks creates that returned an ID.
func reclaimOnCleanup(t *testing.T, p *Provider, spec provider.Spec) {
	t.Helper()
	t.Cleanup(func() {
		bound, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = p.Reclaim(bound, spec.Pool, spec.Session)
	})
}

// requireRefusedBeforeCreate pins where the refusal came from. The workspace
// create must never run, and in the after-probe case the foreign container
// joins inside the pre-create recheck itself, so no earlier check can have
// refused it and no later one can have caught it after a create.
func requireRefusedBeforeCreate(t *testing.T, runner *joinAfterProbeRunner, afterProbe bool) {
	t.Helper()
	require.Zero(t, runner.workspaceCreates(), "the workspace container was created")
	if afterProbe {
		require.True(t, runner.triggeredBy(").recheckWorkspaceNetwork"),
			"the foreign container did not join inside the pre-create recheck")
	}
}

func realNetworkID(t *testing.T, p *Provider, spec provider.Spec) string {
	t.Helper()
	found, err := p.find(t.Context(), kinds[1:], scope{pool: spec.Pool, session: spec.Session})
	require.NoError(t, err)
	require.Len(t, found, 1)
	return found[0].UID
}
