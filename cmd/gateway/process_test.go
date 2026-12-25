package gateway

// These tests run the real worker in a separate OS process: the test binary
// re-executes itself (see TestMain) as `gateway serve`, as a worker with a
// counting backend, or as an unrelated sleeper. No Docker or provider is used,
// so they run on Linux, macOS and Windows.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/shorttemp"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const (
	childServe    = "gateway"
	childCounting = "process-test-counting-worker"
	childSleeper  = "process-test-sleeper"
	countFileEnv  = "DEVSY_GATEWAY_PROCESS_TEST_COUNT_FILE"

	rootCommandName    = "devsy"
	seededWorkspaceID  = "horse-project"
	seededWorkspaceUID = "uid-1"
	bannerPrefix       = "SSH-2.0-devsy-gateway"
	stateStopped       = "stopped"
	stateListen        = "listening"
	stateBindFail      = "bind-failed"
	waitFor            = 30 * time.Second
	tick               = 50 * time.Millisecond
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case childServe:
			os.Exit(runServeChild(os.Args[1:]))
		case childCounting:
			os.Exit(runCountingChild())
		case childSleeper:
			time.Sleep(2 * time.Minute)
			os.Exit(0)
		}
	}
	shorttemp.Run(m)
}

// runServeChild is the real `devsy gateway serve` command line.
func runServeChild(args []string) int {
	root := &cobra.Command{Use: rootCommandName, SilenceUsage: true, SilenceErrors: true}
	gf := flags.DefineGlobalFlags(root.PersistentFlags())
	root.AddCommand(NewGatewayCmd(gf))
	root.SetArgs(args)
	if err := root.ExecuteContext(context.Background()); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		return 1
	}

	return 0
}

// runCountingChild runs the real Worker with a backend that only records that
// it was asked to open a connection.
func runCountingChild() int {
	store, err := gateway.OpenDefault()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		return 1
	}
	countFile := os.Getenv(countFileEnv)
	backend := gateway.BackendFunc(
		func(_ context.Context, d gateway.Decision) (*gateway.BackendConn, error) {
			f, ferr := os.OpenFile(countFile, //nolint:gosec // the parent test names this file
				os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if ferr == nil {
				_, _ = fmt.Fprintln(f, d.Grant.ID)
				_ = f.Close()
			}

			return nil, errors.New("counting backend opens nothing")
		})
	worker, err := gateway.NewWorker(gateway.WorkerOptions{Store: store, Backend: backend})
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := worker.Run(ctx); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		return 1
	}

	return 0
}

// freeLoopbackAddr returns a loopback address the gateway accepts.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	for range 50 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		addr := ln.Addr().String()
		require.NoError(t, ln.Close())
		if _, err := gateway.ParseListenAddress(addr); err == nil {
			return addr
		}
	}
	t.Fatal("no usable free port")

	return ""
}

// saveSeededWorkspace stores the workspace record that seedGrant's grant names,
// so the worker's reconcile pass does not treat that grant as deleted.
func (e *cliEnv) saveSeededWorkspace() {
	e.t.Helper()
	require.NoError(e.t, provider.SaveWorkspaceConfig(
		&provider.Workspace{ID: seededWorkspaceID, UID: seededWorkspaceUID, Context: testContext}))
}

func (e *cliEnv) status() StatusView {
	e.t.Helper()
	var v StatusView
	require.NoError(
		e.t,
		json.Unmarshal([]byte(e.mustRun("status", "--result-format", jsonFormat)), &v),
	)

	return v
}

func (e *cliEnv) workerPID() int {
	e.t.Helper()
	ws, err := e.store.LoadWorker()
	require.NoError(e.t, err)
	require.NotNil(e.t, ws)

	return ws.Process.PID
}

// stopOnCleanup stops the worker at test end, before the home is removed.
func (e *cliEnv) stopOnCleanup() {
	e.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitFor)
		defer cancel()
		_ = e.ctl.Stop(ctx, 10*time.Second)
	})
}

func banner(addr string) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')

	return strings.TrimSpace(line), err
}

func requireBanner(t *testing.T, addr string) {
	t.Helper()
	require.Eventually(t, func() bool {
		line, err := banner(addr)

		return err == nil && strings.HasPrefix(line, bannerPrefix)
	}, waitFor, tick, "the worker process should answer with the gateway SSH banner on %s", addr)
}

func requireClosed(t *testing.T, addr string) {
	t.Helper()
	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return true
		}
		_ = conn.Close()

		return false
	}, waitFor, tick, "nothing should accept connections on %s", addr)
}

func (e *cliEnv) startWorker(addr string) WorkerView {
	e.t.Helper()
	e.mustRun("configure", "--listen", addr, "--advertise-host", advertiseHost)
	e.stopOnCleanup()
	var v WorkerView
	require.NoError(
		e.t,
		json.Unmarshal([]byte(e.mustRun("start", "--result-format", jsonFormat)), &v),
	)

	return v
}

func TestProcessWorkerListensOnExplicitPortInSeparateProcess(t *testing.T) {
	e := newCLIEnv(t)
	addr := freeLoopbackAddr(t)

	v := e.startWorker(addr)

	require.Equal(t, stateListen, v.State)
	require.Equal(t, addr, v.ListenAddress)
	pid := e.workerPID()
	require.Positive(t, pid)
	require.NotEqual(t, os.Getpid(), pid, "the worker must be its own process")
	requireBanner(t, addr)
	st := e.status()
	require.Equal(t, stateListen, st.Worker.State)
	require.Equal(t, addr, st.Worker.ListenAddress)
	require.NotEmpty(t, st.HostKeyFingerprint)
}

func TestProcessWorkerControlEndpointAnswersAndAppliesRevocation(t *testing.T) {
	e := newCLIEnv(t)
	e.saveSeededWorkspace()
	e.seedGrant()
	e.startWorker(freeLoopbackAddr(t))

	out := e.mustRun("sessions", "--result-format", jsonFormat)
	require.JSONEq(t, "[]", out, "an idle worker has no connections")
	_, err := e.run("disconnect", "c-0000000000000000")
	require.ErrorContains(t, err, "connection not found")

	var res RevokeResult
	require.NoError(t, json.Unmarshal(
		[]byte(e.mustRun("revoke", fixedGrantID, "--result-format", jsonFormat)), &res))
	require.Equal(t, appliedByWorker, res.AppliedBy, "a running worker applies the change itself")
	require.Equal(t, res.PolicyGeneration, res.AppliedGeneration)
	p, err := e.store.Load()
	require.NoError(t, err)
	g, ok := p.FindGrant(fixedGrantID)
	require.True(t, ok)
	require.True(t, g.Revoked)
}

func TestProcessWorkerHostKeyFingerprintSurvivesRestart(t *testing.T) {
	e := newCLIEnv(t)
	e.saveSeededWorkspace()
	e.seedGrant()
	addr := freeLoopbackAddr(t)
	e.startWorker(addr)
	first := e.status().HostKeyFingerprint
	require.NotEmpty(t, first)
	firstPID := e.workerPID()

	e.mustRun("stop")
	requireClosed(t, addr)
	require.Equal(t, first, e.status().HostKeyFingerprint, "a stopped gateway keeps its key")
	e.mustRun("start")

	requireBanner(t, addr)
	require.NotEqual(t, firstPID, e.workerPID(), "start after stop launches a new process")
	require.Equal(t, first, e.status().HostKeyFingerprint)
	var cfg ClientConfig
	require.NoError(t, json.Unmarshal(
		[]byte(e.mustRun("config", fixedGrantID, "--result-format", jsonFormat)), &cfg))
	require.Equal(t, first, cfg.Fingerprint)
}

func TestProcessStopClosesListenerAndEndsWorkerProcess(t *testing.T) {
	e := newCLIEnv(t)
	addr := freeLoopbackAddr(t)
	e.startWorker(addr)
	requireBanner(t, addr)
	ws, err := e.store.LoadWorker()
	require.NoError(t, err)
	ref := ws.Process

	e.mustRun("stop")

	requireClosed(t, addr)
	require.Eventually(t, func() bool {
		exited, err := command.ProcessExited(ref)

		return err == nil && exited
	}, waitFor, tick, "the worker process should be gone")
	require.Equal(t, stateStopped, e.status().Worker.State)
	p, err := e.store.Load()
	require.NoError(t, err)
	require.False(t, p.Gateway.Enabled, "stop persists enabled=false")
	e.mustRun("stop") // repeating is harmless
}

func TestProcessBindConflictReportsBindFailedAndNeverScansPorts(t *testing.T) {
	e := newCLIEnv(t)
	var held net.Listener
	var addr string
	for range 50 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		if _, perr := gateway.ParseListenAddress(ln.Addr().String()); perr == nil {
			held, addr = ln, ln.Addr().String()

			break
		}
		_ = ln.Close()
	}
	require.NotNil(t, held)
	t.Cleanup(func() { _ = held.Close() })
	e.mustRun("configure", "--listen", addr, "--advertise-host", advertiseHost)
	e.stopOnCleanup()

	_, err := e.run("start", "--timeout", "30s")

	require.ErrorContains(t, err, "could not bind")
	st := e.status()
	require.Equal(t, stateBindFail, st.Worker.State)
	require.NotEmpty(t, st.Worker.Error)
	require.Empty(t, st.Worker.ListenAddress, "no fallback address is ever opened")
	p, err := e.store.Load()
	require.NoError(t, err)
	require.Equal(t, addr, p.Gateway.ListenAddress, "the configured port is kept")

	require.NoError(t, held.Close())
	e.mustRun("start")
	requireBanner(t, addr)
	require.Equal(t, stateListen, e.status().Worker.State)
}

func TestProcessRepeatedAndConcurrentStartsKeepOneWorker(t *testing.T) {
	e := newCLIEnv(t)
	addr := freeLoopbackAddr(t)
	e.startWorker(addr)
	pid := e.workerPID()

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { _, errs[i] = e.run("start", "--result-format", jsonFormat) })
	}
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, pid, e.workerPID(), "starting again must reuse the running worker")
	requireBanner(t, addr)
	// A second foreground worker for the same home must refuse to run.
	//nolint:gosec // re-executes the test binary
	cmd := exec.Command(os.Args[0], childServe, "serve")
	cmd.Env = os.Environ()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	require.Error(t, cmd.Run())
	require.Contains(t, out.String(), "already running")
	require.Equal(t, pid, e.workerPID())
}

// liveGrant adds an enabled grant for a key the test holds.
func liveGrant(t *testing.T, e *cliEnv) (string, ssh.Signer) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(priv)
	require.NoError(t, err)
	spec := gateway.GrantSpec{
		Label: "process", Context: testContext, WorkspaceUID: "uid-live", WorkspaceID: "live",
		Identity:  gateway.Identity{User: "developer", UID: 1000, GID: 1000},
		PublicKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey())),
	}
	ctx := context.Background()
	out, err := e.ctl.Mutate(ctx, gateway.Mutation{Kind: gateway.MutAddGrant, Grant: &spec})
	require.NoError(t, err)
	_, err = e.ctl.Mutate(ctx, gateway.Mutation{
		Kind: gateway.MutSetWorkspace, Context: testContext,
		WorkspaceUID: "uid-live", Enabled: true,
	})
	require.NoError(t, err)

	return out.Result.Grant.ID, signer
}

// unsignedSigner offers a public key and refuses to prove possession, which is
// what a key query without a signature looks like to the server.
type unsignedSigner struct{ pub ssh.PublicKey }

func (s unsignedSigner) PublicKey() ssh.PublicKey { return s.pub }

func (unsignedSigner) Sign(_ io.Reader, _ []byte) (*ssh.Signature, error) {
	return nil, errors.New("test client will not sign")
}

func dialGateway(addr, user string, signer ssh.Signer) (*ssh.Client, error) {
	return ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
		Timeout:         5 * time.Second,
	})
}

func readCount(path string) int {
	data, err := os.ReadFile(path) //nolint:gosec // the test names this file
	if err != nil {
		return 0
	}

	return len(strings.Fields(string(data)))
}

func TestProcessWorkerRejectsUnknownGrantAndWrongKeyWithoutBackendWork(t *testing.T) {
	e := newCLIEnv(t)
	addr := freeLoopbackAddr(t)
	e.mustRun("configure", "--listen", addr, "--advertise-host", advertiseHost)
	grantID, signer := liveGrant(t, e)
	countFile := filepath.Join(t.TempDir(), "backend-opens")
	e.stopOnCleanup()
	ctx, cancel := context.WithTimeout(context.Background(), waitFor)
	defer cancel()
	_, err := e.ctl.Start(ctx, gateway.StartOptions{
		Executable: os.Args[0],
		Args:       []string{childCounting},
		Env:        append(os.Environ(), countFileEnv+"="+countFile),
		Timeout:    waitFor,
	})
	require.NoError(t, err)
	requireBanner(t, addr)

	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	other, err := ssh.NewSignerFromKey(otherPriv)
	require.NoError(t, err)
	unknown := "g-" + strings.Repeat("a", 32)

	_, err = dialGateway(addr, grantID, other)
	require.Error(t, err, "a key that is not the grant's key is rejected")
	_, err = dialGateway(addr, unknown, signer)
	require.Error(t, err, "an unknown grant is rejected")
	_, err = dialGateway(addr, "root", signer)
	require.Error(t, err, "a username that is not a grant ID is rejected")
	_, err = dialGateway(addr, grantID, unsignedSigner{pub: signer.PublicKey()})
	require.Error(t, err, "a key query without a signature never gets in")
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	require.NoError(t, err)
	require.NoError(t, conn.Close()) // a bare TCP probe

	require.Zero(t, readCount(countFile), "no rejected attempt may reach the backend")
	conns, err := e.ctl.Connections(ctx)
	require.NoError(t, err)
	require.Empty(t, conns, "no rejected attempt may become a live connection")

	// Positive control: the same observation does see a valid connection.
	client, err := dialGateway(addr, grantID, signer)
	if err == nil {
		_ = client.Close()
	}
	require.Eventually(t, func() bool { return readCount(countFile) == 1 }, waitFor, tick,
		"an authorized connection reaches the backend exactly once")
}

func TestProcessStaleWorkerStateNeverKillsUnrelatedProcess(t *testing.T) {
	e := newCLIEnv(t)
	e.mustRun("configure", "--advertise-host", advertiseHost)
	id := currentGatewayID(t, e)
	ref := startUnrelated(t)

	// The worker lock is held by something that does not answer the control
	// endpoint, which is the case Stop answers by terminating the saved worker.
	lock := flock.New(filepath.Join(e.store.Dir(), "worker.lock"))
	locked, err := lock.TryLock()
	require.NoError(t, err)
	require.True(t, locked)
	t.Cleanup(func() { _ = lock.Unlock() })

	// A well-formed identity that belongs to another process, as a recycled PID would show.
	// It carries no tree reference: a recycled PID would not name the unrelated
	// process's job, and a Windows job reference alone is enough to terminate it.
	stale := command.ProcessRef{PID: ref.PID, Identity: "stale-identity"}
	if other, ierr := command.ProcessTreeIdentity(os.Getpid()); ierr == nil && other != "" {
		stale.Identity = other
	}
	unverifiable := command.ProcessRef{PID: ref.PID}
	for name, saved := range map[string]command.ProcessRef{
		"recycled pid with a mismatched identity": stale,
		"pid without any identity":                unverifiable,
	} {
		require.NoError(t, e.store.SaveWorker(gateway.WorkerState{
			GatewayID: id, Process: saved, Status: gateway.WorkerListening, StartedAt: time.Now(),
		}), name)

		err := e.ctl.Stop(context.Background(), time.Second)

		require.Error(t, err, name)
		running, rerr := command.IsRunning(strconv.Itoa(ref.PID))
		require.NoError(t, rerr, name)
		require.True(t, running, "%s: the unrelated process must survive", name)
	}
}

// startUnrelated launches a process that has nothing to do with the gateway
// and returns its reference. It is terminated at test end.
func startUnrelated(t *testing.T) command.ProcessRef {
	t.Helper()
	var ref command.ProcessRef
	err := command.StartSupervisedBackground(command.SupervisedStartOptions{
		Name: "gateway-test-unrelated-" + strconv.Itoa(os.Getpid()),
		OnStarted: func(r command.ProcessRef) error {
			ref = r

			return nil
		},
	}, func() (*exec.Cmd, error) {
		return &exec.Cmd{
			Path: os.Args[0],
			Args: []string{os.Args[0], childSleeper},
			Env:  os.Environ(),
		}, nil
	})
	require.NoError(t, err)
	require.Positive(t, ref.PID)
	t.Cleanup(func() { _ = command.DefaultProcessController().Terminate(ref) })
	require.Eventually(t, func() bool {
		running, err := command.IsRunning(strconv.Itoa(ref.PID))

		return err == nil && running
	}, waitFor, tick)

	return ref
}

func TestProcessWorkerHostKeyIsCheckedByOpenSSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH for Windows checks key file ACLs that a test file cannot satisfy portably")
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no OpenSSH client on PATH")
	}
	e := newCLIEnv(t)
	e.saveSeededWorkspace()
	e.seedGrant()
	addr := freeLoopbackAddr(t)
	e.startWorker(addr)
	requireBanner(t, addr)
	var cfg ClientConfig
	require.NoError(t, json.Unmarshal(
		[]byte(e.mustRun("config", fixedGrantID, "--result-format", jsonFormat)), &cfg))
	host, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	dir := t.TempDir()
	// The client key is not the grant's key. That is enough: the test only
	// needs OpenSSH to reach, or refuse, the host key check.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKey(priv, "")
	require.NoError(t, err)
	keyPath := filepath.Join(dir, "id")
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600))

	try := func(knownHosts string) string {
		known := filepath.Join(dir, "known_hosts")
		require.NoError(t, os.WriteFile(known, []byte(knownHosts+"\n"), 0o600))
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		//nolint:gosec // the test names its own OpenSSH client
		cmd := exec.CommandContext(ctx, sshPath, "-F", os.DevNull, "-i", keyPath,
			"-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
			"-o", "UserKnownHostsFile="+known, "-o", "HostKeyAlias="+cfg.HostKeyAlias,
			"-o", "StrictHostKeyChecking=yes", "-p", port, cfg.User+"@"+host, "true")
		out, _ := cmd.CombinedOutput()

		return string(out)
	}

	good := try(cfg.KnownHostLine)
	require.NotContains(t, good, "Host key verification failed", good)
	require.Contains(t, good, "Permission denied", "the key is wrong, so only auth may fail")

	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	wrongSigner, err := ssh.NewSignerFromKey(wrongPriv)
	require.NoError(t, err)
	wrongLine := cfg.HostKeyAlias + " " + strings.TrimSpace(
		string(ssh.MarshalAuthorizedKey(wrongSigner.PublicKey())),
	)
	bad := try(wrongLine)
	require.Contains(t, bad, "Host key verification failed", bad)
}
