package gateway

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// shortStore opens a Store in a short temp directory: Unix socket paths have
// a small length limit that t.TempDir can exceed.
func shortStore(t testing.TB) *Store {
	t.Helper()
	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	return store
}

// freeAddr returns a loopback address with a free port the gateway accepts.
func freeAddr(t testing.TB) string {
	t.Helper()
	for range 50 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		if _, err := ParseListenAddress(addr); err == nil {
			return addr
		}
	}
	t.Fatal("no usable free port")

	return ""
}

type fakeResolver struct {
	mu    sync.Mutex
	state map[string]WorkspaceInfo
}

func (r *fakeResolver) Lookup(_ context.Context, contextName, uid string) (WorkspaceInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	info, ok := r.state[contextName+"/"+uid]
	if !ok {
		return WorkspaceInfo{}, ErrWorkspaceGone
	}

	return info, nil
}

func (r *fakeResolver) set(contextName, uid, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == nil {
		r.state = map[string]WorkspaceInfo{}
	}
	r.state[contextName+"/"+uid] = WorkspaceInfo{ID: id}
}

func (r *fakeResolver) remove(contextName, uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.state, contextName+"/"+uid)
}

// workerEnv is an in-process worker on a short store.
type workerEnv struct {
	t      testing.TB
	store  *Store
	ctl    *Controller
	fc     *fakeContainer
	res    *fakeResolver
	addr   string
	cancel context.CancelFunc
	done   chan error
	signer ssh.Signer
	grant  Grant
}

// newWorkerEnv prepares a configured policy with one enabled grant but does
// not start the worker.
func newWorkerEnv(t testing.TB) *workerEnv {
	t.Helper()
	store := shortStore(t)
	e := &workerEnv{
		t: t, store: store, ctl: &Controller{Store: store},
		fc: newFakeContainer(t), res: &fakeResolver{}, addr: freeAddr(t),
	}
	spec, signer := testSpec(t, testUID1)
	e.signer = signer
	e.res.set(testContext, testUID1, "project")
	ctx := context.Background()
	e.must(Mutation{Kind: MutConfigure, Listen: e.addr, Advertise: "devbox.example.net"})
	out := e.must(Mutation{Kind: MutAddGrant, Grant: &spec})
	e.grant = *out.Result.Grant
	e.must(
		Mutation{
			Kind:         MutSetWorkspace,
			Context:      testContext,
			WorkspaceUID: testUID1,
			Enabled:      true,
		},
	)
	e.must(Mutation{Kind: MutSetEnabled, Enabled: true})
	_ = ctx

	return e
}

func (e *workerEnv) must(m Mutation) Outcome {
	e.t.Helper()
	out, err := e.ctl.Mutate(context.Background(), m)
	if err != nil {
		e.t.Fatalf("mutate %s: %v", m.Kind, err)
	}

	return out
}

// run starts a worker in this process and waits until it reports listening.
func (e *workerEnv) run() {
	e.t.Helper()
	w, err := NewWorker(WorkerOptions{
		Store: e.store, Backend: e.fc, Resolver: e.res,
		ReconcileInterval: 50 * time.Millisecond,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	done := make(chan error, 1)
	e.done = done
	go func() { done <- w.Run(ctx) }()
	e.t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			done <- err
		case <-time.After(5 * time.Second):
		}
	})
	eventually(e.t, "worker listening", func() bool {
		st, err := e.ctl.Status(context.Background())

		return err == nil && st.Worker != nil && st.Worker.Status == WorkerListening
	})
}

func (e *workerEnv) dial() (*ssh.Client, error) {
	return ssh.Dial("tcp", e.addr, &ssh.ClientConfig{
		User:            e.grant.ID,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(e.signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
		Timeout:         3 * time.Second,
	})
}

func (e *workerEnv) wait() error {
	select {
	case err := <-e.done:
		e.done <- err // leave the result for the cleanup that also waits

		return err
	case <-time.After(10 * time.Second):
		return errors.New("worker did not exit")
	}
}

func portOf(addr string) int {
	_, p, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(p)

	return n
}
