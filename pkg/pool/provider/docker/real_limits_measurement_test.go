//go:build !windows

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"testing"
	"time"

	hostdocker "github.com/devsy-org/devsy/pkg/docker"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

const measurementGoImage = "golang:1.26.9-alpine"

func TestRealEgressWorkspaceLimitsMeasurement(t *testing.T) {
	sidecar := realSidecarImage(t)
	h := newRealDocker(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	cli, err := openExecClient(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cli.Close()) })
	info, err := cli.Info(ctx)
	require.NoError(t, err)
	measurementLog(t, "daemon SwapLimit=%t MemoryLimit=%t PidsLimit=%t CPUCfsQuota=%t "+
		"CgroupVersion=%s NCPU=%d MemTotal=%d ServerVersion=%s OS=%s",
		info.SwapLimit, info.MemoryLimit, info.PidsLimit, info.CPUCfsQuota,
		info.CgroupVersion, info.NCPU, info.MemTotal, info.ServerVersion, info.OperatingSystem)

	events := newRealEventServer(t)
	p := h.egressProvider(t, events.waitReady)
	p.docker = measurementRunner{&onceRunner{h: h}}
	ws := measurementWorkspace{p: p, cli: cli, spec: h.egressSession(t, p, realPool(t), sidecar)}
	ws.spec.Image = measurementImage(t, h)
	ws.start(t, ctx, events)
	ws.measure(t, ctx, info.NCPU)
	ws.spec = h.egressSession(t, p, ws.spec.Pool, sidecar)
	ws.spec.Limits = poolconfig.ResourceLimits{MemoryBytes: 64 << 20, Pids: 128}
	smallEvents := newRealEventServer(t)
	p.waitReady = smallEvents.waitReady
	ws.start(t, ctx, smallEvents)
	ws.enforce(t, ctx)
}

func measurementImage(t *testing.T, h *realDocker) string {
	t.Helper()
	if _, err := h.run(t, 2*time.Minute, verbPull, "--quiet", measurementGoImage); err != nil {
		measurementLog(t, "Go image unavailable; using a shell build workload: %v", err)
		return testImage
	}
	return measurementGoImage
}

type measurementRunner struct{ *onceRunner }

func (r measurementRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	// Hold the image's shell open without changing its command or building an image.
	if len(args) >= 2 && args[0] == nounContainer && args[1] == verbCreate &&
		slices.Contains(args, provider.LabelRole+"="+provider.RoleWorkspace) {
		args = slices.Insert(slices.Clone(args), 2, "--interactive")
	}
	return r.onceRunner.Run(ctx, args...)
}

type measurementWorkspace struct {
	p    *Provider
	cli  *hostdocker.Client
	spec provider.Spec
}

func (w measurementWorkspace) name() string { return resourcePrefix + w.spec.Session + "-workspace" }

func (w measurementWorkspace) start(t *testing.T, ctx context.Context, events *realEvents) {
	t.Helper()
	ln, _ := realEgressSocket(t, w.spec)
	events.serve(t, ln)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		require.NoError(t, errors.Join(w.p.Reclaim(ctx, w.spec.Pool, w.spec.Session),
			w.p.ReleaseShared(ctx, w.spec.Pool)))
	})
	require.NoError(t, w.p.Spawn(ctx, w.spec))
	startErr := w.p.Start(ctx, w.spec.Pool, w.spec.Session, testStartOptions)
	got, err := w.cli.ContainerInspect(ctx, w.name())
	h := got.HostConfig
	measurementLog(t, "workspace verification_ok=%t provider_error=%v inspect_error=%v",
		startErr == nil, startErr, err)
	if h != nil {
		measurementLog(t, "HostConfig Memory=%d MemorySwap=%d PidsLimit=%v NanoCPUs=%d",
			h.Memory, h.MemorySwap, pidsValue(h), h.NanoCPUs)
	}
	require.NoError(t, startErr)
	require.NoError(t, err)
	require.NotNil(t, h)
	want := poolconfig.ResourceLimits{MemoryBytes: 4 << 30, Pids: 1024, NanoCPUs: 2_000_000_000}
	if w.spec.Limits.MemoryBytes != 0 {
		want.MemoryBytes, want.Pids = w.spec.Limits.MemoryBytes, w.spec.Limits.Pids
	}
	require.Equal(t, want.MemoryBytes, h.Memory)
	require.Equal(t, want.MemoryBytes, h.MemorySwap)
	require.Equal(t, want.Pids, pidsValue(h))
	require.Equal(t, want.NanoCPUs, h.NanoCPUs)
}

func pidsValue(h *container.HostConfig) any {
	if h.PidsLimit == nil {
		return nil
	}
	return *h.PidsLimit
}

func (w measurementWorkspace) measure(t *testing.T, ctx context.Context, cores int) {
	t.Helper()
	ctxStats, cancel := context.WithCancel(ctx)
	done := make(chan measurementStats, 1)
	go func() { done <- readMeasurementStats(ctxStats, w) }()
	defer func() {
		cancel()
		s := <-done
		measurementLog(t, "stats samples=%d peak_memory_bytes=%d cache_at_peak_bytes=%d "+
			"peak_working_set_bytes=%d peak_pids=%d mean_cpu_cores=%.3f peak_cpu_cores=%.3f error=%v",
			s.samples, s.memory, s.cache, s.working, s.pids, s.cpu/max(s.wall, 1), s.peakCPU, s.err)
		require.NoError(t, s.err)
		require.Greater(t, s.samples, 1)
	}()
	if w.spec.Image == testImage || !w.run(t, ctx, "go-build", measurementBuild) {
		const shellBuild = `dd if=/dev/zero bs=1M count=128 | gzip >/dev/null`
		require.True(t, w.run(t, ctx, "shell-build", shellBuild))
	}
	require.True(t, w.run(t, ctx, "agent", measurementAgent, strconv.Itoa(cores)))
	require.False(t, w.state(t, ctx).OOMKilled)
}

func (w measurementWorkspace) run(
	t *testing.T,
	ctx context.Context,
	label string,
	args ...string,
) bool {
	t.Helper()
	start := time.Now()
	result, err := w.p.Exec(ctx, w.spec.Pool, w.spec.Session, provider.ExecRequest{
		Argv: append([]string{"sh", "-ec", args[0], label}, args[1:]...), Timeout: 3 * time.Minute,
	})
	measurementLog(t, "%s wall=%s exit=%d timeout=%t error=%v",
		label, time.Since(start), result.ExitCode, result.TimedOut, err)
	measurementLog(t, "%s stdout=%q stderr=%q", label, result.Stdout, result.Stderr)
	return err == nil && !result.TimedOut && result.ExitCode == 0
}

const measurementBuild = `
mkdir -p /tmp/measure; cd /tmp/measure
printf 'module measurement\ngo 1.26.9\n' >go.mod
cat >main.go <<'GO'
package main
import (_ "net/http"; _ "crypto/tls"; _ "encoding/json"; _ "go/parser")
func main() {}
GO
export GOCACHE=/tmp/measure/cache GOPATH=/tmp/measure/gopath CGO_ENABLED=0
export GOPROXY=off GONOSUMDB='*' GOFLAGS=-mod=mod GOTOOLCHAIN=local
exec go build -o /tmp/x .
`

const measurementAgent = `
children=""; i=0
while [ "$i" -lt 64 ]; do sleep 2 & i=$((i+1)); done
i=0
while [ "$i" -lt "$1" ]; do sha256sum /dev/zero & children="$children $!"; i=$((i+1)); done
trap 'kill $children 2>/dev/null || true' EXIT
(head -c 536870912 /dev/zero; sleep 5) | tail -c 536870912 >/dev/null
kill $children 2>/dev/null || true
wait
`

func (w measurementWorkspace) enforce(t *testing.T, ctx context.Context) {
	t.Helper()
	require.True(t, w.run(t, ctx, "fork-limit", `
seq 200 | xargs -n 1 -P 200 sh -c 'exec sleep 4' sh || true
file=/sys/fs/cgroup/pids.events
if [ ! -r "$file" ]; then file=/sys/fs/cgroup/pids/pids.events; fi
read -r name hits <"$file"; printf 'pids.events %s %s\n' "$name" "$hits"
[ "$name" = max ] && [ "$hits" -gt 0 ]
`))
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	opts := container.AttachOptions{Stream: true, Stdin: true}
	a, err := w.cli.ContainerAttach(ctx, w.name(), opts)
	require.NoError(t, err)
	defer a.Close()
	stop := context.AfterFunc(ctx, a.Close)
	defer stop()
	const allocate = "exec awk 'BEGIN { s=\"x\"; while (length(s)<167772160) s=s s; exit 0 }'\n"
	_, err = io.WriteString(a.Conn, allocate)
	require.NoError(t, err)
	done, errs := w.cli.ContainerWait(ctx, w.name(), container.WaitConditionNotRunning)
	select {
	case err := <-errs:
		require.NoError(t, err)
	case result := <-done:
		require.Nil(t, result.Error)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	state := w.state(t, ctx)
	require.True(t, state.OOMKilled)
	require.Equal(t, 137, state.ExitCode)
}

func (w measurementWorkspace) state(t *testing.T, ctx context.Context) *container.State {
	t.Helper()
	got, err := w.cli.ContainerInspect(ctx, w.name())
	require.NoError(t, err)
	require.NotNil(t, got.State)
	s := got.State
	measurementLog(t, "state OOMKilled=%t exit=%d running=%t", s.OOMKilled, s.ExitCode, s.Running)
	return got.State
}

type measurementStats struct {
	samples                      int
	memory, cache, working, pids uint64
	cpu, wall, peakCPU           float64
	err                          error
}

func readMeasurementStats(ctx context.Context, w measurementWorkspace) (s measurementStats) {
	stream, err := w.cli.ContainerStats(ctx, w.name(), true)
	if err != nil {
		s.err = err
		return s
	}
	defer func() { _ = stream.Body.Close() }()
	decoder := json.NewDecoder(stream.Body)
	var previous container.StatsResponse
	for ctx.Err() == nil {
		var current container.StatsResponse
		if err := decoder.Decode(&current); err != nil {
			if ctx.Err() == nil {
				s.err = err
			}
			break
		}
		s.add(previous, current)
		previous = current
	}
	return s
}

func (s *measurementStats) add(previous, current container.StatsResponse) {
	s.samples++
	mem := current.MemoryStats
	cache := max(mem.Stats["total_inactive_file"], mem.Stats["inactive_file"])
	if mem.Usage > s.memory {
		s.memory, s.cache = mem.Usage, cache
	}
	s.working = max(s.working, mem.Usage-min(mem.Usage, cache))
	s.pids = max(s.pids, current.PidsStats.Current)
	wall := current.Read.Sub(previous.Read).Seconds()
	a, b := previous.CPUStats.CPUUsage.TotalUsage, current.CPUStats.CPUUsage.TotalUsage
	if !previous.Read.IsZero() && wall > 0 && b >= a {
		cpu := float64(b-a) / float64(time.Second)
		s.cpu, s.wall, s.peakCPU = s.cpu+cpu, s.wall+wall, max(s.peakCPU, cpu/wall)
	}
}

func measurementLog(t *testing.T, format string, args ...any) {
	t.Helper()
	t.Logf("LIMITS-MEASUREMENT "+format, args...)
}
