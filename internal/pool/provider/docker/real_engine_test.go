//go:build !windows

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/events"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func TestRealEgressEngineStopOrder(t *testing.T) {
	image := realSidecarImage(t)
	if !(&realDocker{}).nativeLinux(t) {
		require.NotEqual(t, "1", os.Getenv(requireNative), "native Linux Docker daemon required")
		t.Skip("the native Linux daemon is required for the events socket")
	}
	t.Run("denials survive stop", func(t *testing.T) {
		h := newRealDocker(t)
		f := newRealEngine(t, h, image)
		f.useWorkspaceImage(t, h)
		traffic := newRealDenyTraffic()
		adm, err := f.run(t, func(ctx context.Context, id string) error {
			f.beforeReclaim = traffic.stopBeforeReclaim
			return traffic.start(ctx, id)
		})
		require.NoError(t, err)
		f.requireClean(t, h, adm)
		require.NoError(t, f.trafficErr)
		require.GreaterOrEqual(t, len(traffic.ports), realDenyMinimum)
		f.requireDenials(t, adm.Session.ID, traffic.ports)
		f.requireEnd(t, adm.Session.ID, engine.EndCompleted)
	})
	t.Run("refused start is clean", func(t *testing.T) {
		h := newRealDocker(t)
		f := newRealEngine(t, h, image)
		f.useWorkspaceImage(t, h)
		f.joinForeignContainer(t, h)
		called := false
		adm, err := f.run(t, func(context.Context, string) error {
			called = true
			return nil
		})
		require.ErrorIs(t, err, provider.ErrPolicyFailed)
		require.False(t, called)
		f.requireClean(t, h, adm)
		f.requireEnd(t, adm.Session.ID, engine.EndFailed)
	})
}

type realEngine struct {
	*Provider
	pool          string
	hub           *channel.Hub
	store         *session.Store
	audit         *audit.Store
	writer        *audit.Writer
	spec          provider.Spec
	channel       *channel.Channel
	recorder      *events.Recorder
	beforeReclaim func(context.Context, string) error
	afterSpawn    func(provider.Spec)
	trafficErr    error
	reclaimed     bool
}

func newRealEngine(t *testing.T, h *realDocker, sidecarImage string) *realEngine {
	t.Helper()
	const version = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
	pool := realPool(t)
	layout, err := session.NewLayout(t.TempDir(), pool)
	require.NoError(t, err)
	lock, err := layout.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lock.Release()) })
	st, err := session.OpenStore(layout.SessionsDir(), pool, lock,
		session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	astore, err := audit.Open(layout.AuditDir())
	require.NoError(t, err)
	writer, err := audit.NewWriter(astore, audit.WriterConfig{
		Pool: pool, Host: "h_test", PolicyVersion: version, ConfigVersion: version,
	})
	require.NoError(t, err)
	hub := channel.NewHub(nil)
	root := shortEgressDir(t)
	p := New(&onceRunner{h: h}, WithPoolLock(lock), WithEgressReadiness(hub.Wait),
		WithStateDir(filepath.Join(root, "s")), WithLockDir(filepath.Join(root, "locks")))
	spec := egressTestSpec()
	spec.Egress.Image = sidecarImage
	return &realEngine{
		Provider: p,
		pool:     pool,
		hub:      hub,
		store:    st,
		audit:    astore,
		writer:   writer,
		spec:     spec,
	}
}

func (f *realEngine) Open(s session.Session) (engine.SessionChannel, error) {
	rec, err := events.New(events.Config{
		Sink: f.writer, Session: s.ID,
		Actor:       envelope.Actor{Kind: envelope.ActorAgent, ID: "test-agent"},
		ShowAddress: func(string) bool { return true },
	})
	if err != nil {
		return nil, err
	}
	ch, err := f.OpenEventsChannel(f.hub, s.Pool, s.ID, rec)
	if err != nil {
		return nil, err
	}
	f.channel, f.recorder = ch, rec
	return f, nil
}

func (f *realEngine) Wait(ctx context.Context, id string) error { return f.hub.Wait(ctx, id) }

func (f *realEngine) Socket() string { return f.channel.Socket() }

func (f *realEngine) Close() error {
	err := f.channel.Close()
	if !f.reclaimed {
		return errors.Join(
			err,
			errors.New("session channel closed before Docker Reclaim completed"),
		)
	}
	return err
}

func (f *realEngine) Spawn(ctx context.Context, spec provider.Spec) error {
	if err := f.Provider.Spawn(ctx, spec); err != nil {
		return err
	}
	if f.afterSpawn != nil {
		f.afterSpawn(spec)
	}
	return nil
}

func (f *realEngine) Reclaim(ctx context.Context, pool, id string) error {
	if f.beforeReclaim != nil {
		f.trafficErr = f.beforeReclaim(ctx, id)
	}
	err := f.Provider.Reclaim(ctx, pool, id)
	f.reclaimed = err == nil
	return err
}

func (f *realEngine) run(
	t *testing.T,
	job func(context.Context, string) error,
) (session.Admission, error) {
	t.Helper()
	eng, err := engine.New(engine.Config{
		Pool: f.pool, Store: f.store, Audit: f.writer, Provider: f, Channels: f,
		SpawnSpec: func(session.Session) provider.Spec { return f.spec },
	})
	require.NoError(t, err)
	adm, err := eng.Run(t.Context(), "stop-test", job)
	if f.channel != nil {
		t.Cleanup(func() { require.NoError(t, f.channel.Close()) })
	}
	return adm, err
}

func (f *realEngine) useWorkspaceImage(t *testing.T, h *realDocker) {
	t.Helper()
	tag := h.buildWorkspaceImage(t, "devsy-pool-stop-test:"+f.pool,
		"FROM "+curlImage+"\nENTRYPOINT [\"/bin/sleep\"]\nCMD [\"300\"]\n")
	f.spec.Image = h.must(t, nounImage, verbImageInspect, flagFormat, "{{.Id}}", "--", tag)
}

// joinForeignContainer attaches a container the provider did not create to the
// session network between Spawn and Start, so Start refuses the session. The
// container is removed just before Reclaim because Docker cannot remove a
// network that still has an endpoint.
func (f *realEngine) joinForeignContainer(t *testing.T, h *realDocker) {
	t.Helper()
	f.afterSpawn = func(spec provider.Spec) {
		network := realNetworkID(t, f.Provider, spec)
		foreign := h.must(t, nounContainer, verbCreate, flagNetwork, network,
			"--", testImage, "sleep", "300")
		remove := func() {
			_, _ = h.run(t, time.Minute, nounContainer, "rm", flagForce, "--", foreign)
		}
		t.Cleanup(remove)
		h.must(t, nounContainer, verbStart, "--", foreign)
		f.beforeReclaim = func(context.Context, string) error {
			remove()
			return nil
		}
	}
}

func (f *realEngine) requireClean(t *testing.T, h *realDocker, adm session.Admission) {
	t.Helper()
	require.Equal(t, session.StateDeleted, adm.Session.State)
	require.True(t, f.reclaimed)
	require.NotNil(t, f.channel)
	require.NoFileExists(t, f.channel.Socket())
	h.requireClean(t)
}

func (f *realEngine) requireDenials(t *testing.T, id string, want []json.Number) {
	t.Helper()
	require.NoError(t, f.recorder.Flush())
	require.Equal(t, events.Stats{}, f.recorder.Stats())
	var ports []any
	require.NoError(t, f.audit.Scan("", "", func(_ string, raw []byte) error {
		record, err := envelope.DecodeStrict(raw)
		if err != nil {
			return err
		}
		if record.Type == envelope.AuditEgressDeny {
			require.Equal(t, id, record.Session)
			require.Equal(t, refusedHost, record.Data[attrkey.ServerAddress])
			require.Equal(t, string(egress.NotAllowed), record.Data[attrkey.EgressReason])
			ports = append(ports, record.Data[attrkey.ServerPort])
		}
		return nil
	}))
	require.ElementsMatch(t, want, ports)
}

func (f *realEngine) requireEnd(t *testing.T, id string, reason engine.EndReason) {
	t.Helper()
	count := 0
	require.NoError(t, f.audit.Scan("", "", func(_ string, raw []byte) error {
		record, err := envelope.DecodeStrict(raw)
		if err != nil {
			return err
		}
		if record.Type == envelope.AuditSessionEnd {
			require.Equal(t, id, record.Session)
			require.Equal(t, string(reason), record.Data[attrkey.SessionEndReason])
			count++
		}
		return nil
	}))
	require.Equal(t, 1, count)
}

const realDenyMinimum = 8

type realDenyTraffic struct {
	ready    chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
	ports    []json.Number
	err      error
}

func newRealDenyTraffic() *realDenyTraffic {
	return &realDenyTraffic{
		ready: make(chan struct{}),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
}

func (d *realDenyTraffic) start(ctx context.Context, id string) error {
	go d.send(ctx, id)
	select {
	case <-d.ready:
		return nil
	case <-d.done:
		return d.err
	}
}

func (d *realDenyTraffic) send(ctx context.Context, id string) {
	defer close(d.done)
	workspace := resourcePrefix + id + "-workspace"
	for i := range events.DefaultMaxKeys {
		select {
		case <-d.stop:
			return
		default:
		}
		// Distinct ports keep the recorder from coalescing repeated denies.
		port := strconv.Itoa(20000 + i)
		if d.err = realEngineCurlDeny(ctx, workspace, port); d.err != nil {
			return
		}
		d.ports = append(d.ports, json.Number(port))
		if len(d.ports) == realDenyMinimum {
			close(d.ready)
		}
	}
}

func realEngineCurlDeny(ctx context.Context, workspace, port string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, err := (CLI{}).Run(
		ctx,
		nounContainer,
		"exec",
		"--",
		workspace,
		"curl",
		"-q",
		"--silent",
		"--show-error",
		"--max-time",
		"5",
		"https://"+refusedHost+":"+port+"/",
	)
	if err == nil || !strings.Contains(err.Error(), "CONNECT tunnel failed, response 403") {
		return fmt.Errorf("expected a proxy refusal for port %s, got %v", port, err)
	}
	return nil
}

func (d *realDenyTraffic) stopBeforeReclaim(ctx context.Context, id string) error {
	// Count only sends before Docker Reclaim starts, including the last in-flight curl.
	d.stopOnce.Do(func() { close(d.stop) })
	<-d.done
	// A 403 follows the send attempt. Check the sidecar did not report a failed send.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	logs, err := (CLI{}).run(ctx, true, nounContainer, "logs", "--", resourcePrefix+id+"-sidecar")
	if err != nil {
		return errors.Join(d.err, fmt.Errorf("read sidecar logs: %w: %s", err, logs))
	}
	logText := string(logs)
	if strings.Contains(logText, "egress channel send failed") ||
		strings.Contains(logText, "egress decision dropped") {
		return errors.Join(d.err, fmt.Errorf("sidecar reported an unsent decision: %s", logs))
	}
	return d.err
}
