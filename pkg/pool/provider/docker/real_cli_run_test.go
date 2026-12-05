//go:build linux

package docker_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/cmd"
	"github.com/devsy-org/devsy/internal/pooltest"
	"github.com/devsy-org/devsy/pkg/pool/audit"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/provider/docker"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const cliProcessEnv = "DEVSY_POOL_CLI_TEST_PROCESS"

func TestRealEgressPoolCLIInterruptReusesSlot(t *testing.T) {
	if os.Getenv("DEVSY_POOL_DOCKER") != "1" {
		t.Skip("set DEVSY_POOL_DOCKER=1 to run against native Linux Docker")
	}
	sidecar := os.Getenv("DEVSY_POOL_SIDECAR_IMAGE")
	if sidecar == "" {
		require.NotEqual(
			t,
			"1",
			os.Getenv("DEVSY_POOL_REQUIRE_NATIVE"),
			"set DEVSY_POOL_SIDECAR_IMAGE",
		)
		t.Skip("set DEVSY_POOL_SIDECAR_IMAGE to a locally built sidecar image")
	}
	require.NotZero(t, os.Geteuid(), "the pool requires a non-root host process")
	host := newLocalCLIPool(t)
	host.up(t, sidecar)

	first := host.runAgent(t, "first")
	active := host.waitForJob(t, "job-first", func(row session.Session) bool {
		return row.State == session.StateBusy && host.jobMarker(t, row.ID)
	})
	require.NotEmpty(t, active.ID)
	filter := provider.LabelSession + "=" + active.ID
	require.Len(
		t,
		strings.Fields(host.docker(t, "container", "ls", "-aq", "--filter", "label="+filter)),
		2,
	)
	require.NotEmpty(t, host.docker(t, "network", "ls", "-q", "--filter", "label="+filter))

	require.NoError(t, first.cmd.Process.Signal(os.Interrupt))
	var exit *exec.ExitError
	require.ErrorAs(t, first.wait(t, 10*time.Second), &exit, "%s", first.stderr.String())
	require.Equal(t, 130, exit.ExitCode(), "%s", first.stderr.String())
	ended := host.waitForJob(t, "job-first", deleted)
	require.Equal(t, active.ID, ended.ID)
	require.Equal(t, "interrupted", ended.EndReason)
	host.requireNoResources(t)

	second := host.runAgent(t, "second")
	require.NoError(t, second.wait(t, time.Minute), "%s", second.stderr.String())
	require.Equal(t, "second job finished\n", second.stdout.String())
	row := host.waitForJob(t, "job-second", deleted)
	require.NotEqual(t, ended.ID, row.ID)
	require.Equal(t, "completed", row.EndReason)
	require.True(t, row.Started)
	host.requireNoResources(t)
	host.requireAudit(t, ended.ID, row.ID)

	require.NoError(t, host.daemon.cmd.Process.Signal(os.Interrupt))
	require.NoError(t, host.daemon.wait(t, 40*time.Second), "%s", host.daemon.stderr.String())
}

func TestPoolLocalCLIProcess(t *testing.T) {
	if os.Getenv(cliProcessEnv) != "1" {
		return
	}
	os.Args = append(os.Args[:1], os.Args[3:]...)
	cmd.Execute()
}

type localCLIPool struct {
	name, home, file, checkout string
	layout                     session.Layout
	daemon                     *poolCLIProcess
}

func newLocalCLIPool(t *testing.T) *localCLIPool {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "dpool-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(home)) })
	p := &localCLIPool{
		name: "cli-" + uuid.NewString()[:8],
		home: home,
		file: filepath.Join(home, "pool.yaml"),
	}
	p.layout, err = session.NewLayout(filepath.Join(home, "pools"), p.name)
	require.NoError(t, err)
	image := p.buildFixtureImage(t)
	dir, pin := pooltest.Checkout(t, fmt.Sprintf(`{"image":%q}`, image))
	p.checkout = dir
	conf := fmt.Sprintf(`apiVersion: devsy.sh/v1alpha1
kind: Pool
metadata: {name: %s}
spec:
  source: {repo: "https://example.test/fixture", ref: "%s"}
  provider: {name: docker}
  capacity: {maxConcurrent: 1, maxQueued: 0}
  lifecycle: {spawnTimeout: 45s, jobTimeout: 2m, idleTimeout: 2m, ttl: 5m}
  egress: {default: deny}
  agents:
    first: {command: ["/fixture", "first"]}
    second: {command: ["/fixture", "second"]}
`, p.name, pin)
	require.NoError(t, os.WriteFile(p.file, []byte(conf), 0o600))
	return p
}

func (p *localCLIPool) buildFixtureImage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src, err := os.ReadFile("testdata/pool_cli_job.go")
	require.NoError(t, err)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	require.NoError(t, root.WriteFile("job.go", src, 0o600))
	build := exec.CommandContext(t.Context(), "go", "build", "-o", "fixture", "job.go")
	build.Dir = dir
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOTOOLCHAIN=local", "GO111MODULE=off")
	out, err := build.CombinedOutput()
	require.NoError(t, err, "%s", out)
	const dockerfile = "FROM scratch\nCOPY fixture /fixture\nWORKDIR /tmp\nENTRYPOINT [\"/fixture\", \"idle\"]\n"
	require.NoError(t, root.WriteFile("Dockerfile", []byte(dockerfile), 0o600))
	image := "devsy-pool-cli-fixture:" + p.name
	p.docker(t, "build", "--pull=false", "--network=none", "--tag", image, dir)
	t.Cleanup(func() { p.docker(t, "image", "rm", "--", image) })
	return image
}

func (p *localCLIPool) runAgent(t *testing.T, name string) *poolCLIProcess {
	t.Helper()
	return p.start(t, "run", p.name, "--file", p.file, "--agent", name, "--request-id", "job-"+name)
}

func (p *localCLIPool) up(t *testing.T, sidecar string) {
	t.Helper()
	t.Cleanup(func() { p.removeTestResources(t) })
	p.daemon = p.start(
		t,
		"up",
		"--file",
		p.file,
		"--local-checkout",
		p.checkout,
		"--local-sidecar-image",
		sidecar,
	)
	require.Eventually(t, func() bool {
		got, err := p.query(t.Context(), `{"v":1,"op":"ping"}`)
		return err == nil && got.Type == "pong"
	}, 10*time.Second, 25*time.Millisecond, "pool socket did not become ready")
}

func (p *localCLIPool) waitForJob(
	t *testing.T,
	key string,
	expect func(session.Session) bool,
) session.Session {
	t.Helper()
	var row session.Session
	require.Eventually(t, func() bool {
		req := fmt.Sprintf(`{"v":1,"op":"status","request_id":%q}`, key)
		got, err := p.query(t.Context(), req)
		if err != nil || got.Record == nil {
			return false
		}
		row = *got.Record
		return expect(row)
	}, time.Minute, 100*time.Millisecond, "job %s did not reach the expected state", key)
	return row
}

func deleted(row session.Session) bool { return row.State == session.StateDeleted }

func (p *localCLIPool) jobMarker(t *testing.T, id string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := (docker.CLI{}).Run(ctx, "exec", "devsy-pool-"+id+"-workspace", "/fixture", "check")
	return err == nil
}

type poolReply struct {
	Type   string           `json:"type"`
	Record *session.Session `json:"record"`
}

func (p *localCLIPool) query(ctx context.Context, request string) (poolReply, error) {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", p.layout.SocketPath())
	if err != nil {
		return poolReply{}, err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		return poolReply{}, err
	}
	if _, err := fmt.Fprintln(conn, request); err != nil {
		return poolReply{}, err
	}
	var reply poolReply
	err = json.NewDecoder(conn).Decode(&reply)
	return reply, err
}

func (p *localCLIPool) docker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := (docker.CLI{}).Run(ctx, args...)
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

func (p *localCLIPool) requireNoResources(t *testing.T) {
	t.Helper()
	for _, label := range []string{provider.LabelPool, provider.LabelShared} {
		filter := "label=" + label + "=" + p.name
		require.Empty(t, p.docker(t, "container", "ls", "-aq", "--filter", filter))
		require.Empty(t, p.docker(t, "network", "ls", "-q", "--filter", filter))
	}
}

func (p *localCLIPool) removeTestResources(t *testing.T) {
	t.Helper()
	pool := "label=" + provider.LabelPool + "=" + p.name
	shared := "label=" + provider.LabelShared + "=" + p.name
	for id := range strings.FieldsSeq(p.docker(t, "container", "ls", "-aq", "--filter", pool)) {
		p.docker(t, "container", "rm", "--force", "--volumes", "--", id)
	}
	for _, filter := range []string{pool, shared} {
		for id := range strings.FieldsSeq(p.docker(t, "network", "ls", "-q", "--filter", filter)) {
			p.docker(t, "network", "rm", "--", id)
		}
	}
}

type poolCLIProcess struct {
	cmd            *exec.Cmd
	stdout, stderr bytes.Buffer
	done           chan struct{}
	err            error
}

func (p *localCLIPool) start(t *testing.T, args ...string) *poolCLIProcess {
	t.Helper()
	child := &poolCLIProcess{done: make(chan struct{})}
	executable, err := os.Executable()
	require.NoError(t, err)
	argv := append(
		[]string{executable, "-test.run=^TestPoolLocalCLIProcess$", "--", "pool"},
		args...)
	child.cmd = &exec.Cmd{Path: executable, Args: argv}
	child.cmd.Env = append(
		os.Environ(),
		cliProcessEnv+"=1",
		"DEVSY_HOME="+p.home,
		"DEVSY_DISABLE_TELEMETRY=true",
	)
	child.cmd.Stdout, child.cmd.Stderr = &child.stdout, &child.stderr
	require.NoError(t, child.cmd.Start())
	go func() {
		child.err = child.cmd.Wait()
		close(child.done)
	}()
	t.Cleanup(func() {
		select {
		case <-child.done:
		default:
			_ = child.cmd.Process.Kill()
			<-child.done
		}
		if t.Failed() {
			t.Logf(
				"pool %s stdout:\n%s\nstderr:\n%s",
				args[0],
				child.stdout.String(),
				child.stderr.String(),
			)
		}
	})
	return child
}

func (p *poolCLIProcess) wait(t *testing.T, limit time.Duration) error {
	t.Helper()
	select {
	case <-p.done:
		return p.err
	case <-time.After(limit):
		t.Fatal("pool CLI did not exit")
		return errors.New("pool CLI did not exit")
	}
}

func (p *localCLIPool) requireAudit(t *testing.T, first, second string) {
	t.Helper()
	reader, err := audit.OpenReader(p.layout.AuditDir())
	require.NoError(t, err)
	var events []cliAuditEvent
	err = reader.Scan(audit.ReaderFilter{}, func(raw []byte) error {
		var event cliAuditEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			return err
		}
		events = event.appendLifecycle(events)
		return nil
	}, func(err error) { t.Error(err) })
	require.NoError(t, err)
	require.Equal(t, []cliAuditEvent{
		{Type: envelope.AuditPolicyApply, Value: provider.PolicyOK},
		{Type: envelope.AuditSessionReady, Session: first},
		{Type: envelope.AuditSessionEnd, Session: first, Value: "interrupted"},
		{Type: envelope.AuditSessionReclaim, Session: first},
		{Type: envelope.AuditPolicyApply, Value: provider.PolicyOK},
		{Type: envelope.AuditSessionReady, Session: second},
		{Type: envelope.AuditSessionEnd, Session: second, Value: "completed"},
		{Type: envelope.AuditSessionReclaim, Session: second},
	}, events)
}

type cliAuditEvent struct {
	Type    string         `json:"type"`
	Session string         `json:"session"`
	Data    map[string]any `json:"data"`
	Value   string         `json:"-"`
}

func (e cliAuditEvent) appendLifecycle(events []cliAuditEvent) []cliAuditEvent {
	switch e.Type {
	case envelope.AuditPolicyApply:
		e.Value, _ = e.Data[attrkey.PolicyVerifyResult].(string)
	case envelope.AuditSessionEnd:
		e.Value, _ = e.Data[attrkey.SessionEndReason].(string)
	case envelope.AuditSessionReady, envelope.AuditSessionReclaim:
	default:
		return events
	}
	e.Data = nil
	return append(events, e)
}
