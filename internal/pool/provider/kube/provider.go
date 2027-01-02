package kube

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

const (
	kindWorkspace = "workspace"
	kindSidecar   = "sidecar"
	kindProbe     = "probe"
	kindPolicy    = "network_policy"
	kindSecret    = "config"

	defaultReadyTimeout = 2 * time.Minute
	removeTimeout       = time.Minute
	recordTimeout       = 10 * time.Second
	pollEvery           = 200 * time.Millisecond
)

var ErrReclaimIncomplete = errors.New("session resources may remain")

type Transport interface {
	Stream(ctx context.Context, pod string, argv []string, streams Streams) (int, error)
	Logs(ctx context.Context, pod string) ([]byte, error)
}

type Streams struct {
	In       io.Reader
	Out, Err io.Writer
}

type Config struct {
	Client           kubernetes.Interface
	Transport        Transport
	Namespace        string
	StateDir         string
	RuntimeClassName string
	PullSecrets      []string
	ReadyTimeout     time.Duration
	Ready            func(context.Context, string) error
}

type Provider struct {
	cfg    Config
	mu     sync.Mutex
	relays map[string]func()
	locks  map[string]*sync.Mutex
}

func New(cfg Config) *Provider {
	cfg.ReadyTimeout = cmp.Or(cfg.ReadyTimeout, defaultReadyTimeout)
	return &Provider{cfg: cfg, relays: map[string]func(){}, locks: map[string]*sync.Mutex{}}
}

var _ provider.Provider = (*Provider)(nil)

func checkSession(ctx context.Context, pool, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !session.OwnsID(pool, id) {
		return provider.ErrInvalidSession
	}
	return nil
}

func selector(pool, id string) metav1.ListOptions {
	s := provider.LabelPool + "=" + pool
	if id != "" {
		s += "," + provider.LabelSession + "=" + id
	}
	return metav1.ListOptions{LabelSelector: s}
}

func (p *Provider) ReleaseShared(ctx context.Context, _ string) error { return ctx.Err() }

func (p *Provider) List(ctx context.Context, pool string) ([]provider.Resource, error) {
	return p.list(ctx, pool, "")
}

func podKind(pod corev1.Pod) string {
	switch pod.Labels[provider.LabelRole] {
	case provider.RoleSidecar:
		return kindSidecar
	case provider.RoleProbe:
		return kindProbe
	default:
		return kindWorkspace
	}
}

func (p *Provider) Delete(ctx context.Context, pool string, r provider.Resource) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.UID == "" {
		return provider.ErrUIDRequired
	}
	owned, err := p.owns(ctx, pool, r)
	if err != nil || !owned {
		return err
	}
	if err := p.stopPodsFirst(ctx, pool, r); err != nil {
		return err
	}
	return p.remove(ctx, r)
}

func (p *Provider) Reclaim(ctx context.Context, pool, id string) error {
	if err := checkSession(ctx, pool, id); err != nil {
		return err
	}
	defer p.lock(id)()
	return p.tearDown(ctx, pool, id, func(provider.Resource) bool { return true })
}

func (p *Provider) owns(ctx context.Context, pool string, r provider.Resource) (bool, error) {
	listed, err := p.list(ctx, pool, "")
	return slices.ContainsFunc(listed, func(have provider.Resource) bool {
		return have.Kind == r.Kind && have.Name == r.Name && have.UID == r.UID &&
			have.Labels[provider.LabelSession] == r.Labels[provider.LabelSession]
	}), err
}

func (p *Provider) stopPodsFirst(ctx context.Context, pool string, r provider.Resource) error {
	id := r.Labels[provider.LabelSession]
	if r.Kind != kindPolicy || id == "" {
		return nil
	}
	return p.sweep(ctx, pool, id, isPod)
}

func (p *Provider) tearDown(
	ctx context.Context, pool, id string, match func(provider.Resource) bool,
) error {
	if err := p.sweep(ctx, pool, id, isPod); err != nil {
		return err
	}
	p.stopRelay(id)
	return p.sweep(ctx, pool, id, match)
}

func (p *Provider) sweep(
	ctx context.Context, pool, id string, match func(provider.Resource) bool,
) error {
	ctx, cancel := context.WithTimeout(ctx, removeTimeout)
	defer cancel()
	for {
		listed, err := p.list(ctx, pool, id)
		if err != nil {
			return errors.Join(ErrReclaimIncomplete, err)
		}
		left, err := p.removeMatching(ctx, listed, match)
		if left == 0 {
			return nil
		}
		if waitErr := pause(ctx); waitErr != nil {
			return errors.Join(ErrReclaimIncomplete, err, waitErr)
		}
	}
}

func (p *Provider) removeMatching(
	ctx context.Context, listed []provider.Resource, match func(provider.Resource) bool,
) (left int, err error) {
	for _, r := range listed {
		if !match(r) {
			continue
		}
		left++
		if r.Kind != kindPolicy || !slices.ContainsFunc(listed, isPod) {
			err = errors.Join(err, p.remove(ctx, r))
		}
	}
	return left, err
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pollEvery):
		return nil
	}
}

func (p *Provider) lock(id string) func() {
	p.mu.Lock()
	mutex := p.locks[id]
	if mutex == nil {
		mutex = &sync.Mutex{}
		p.locks[id] = mutex
	}
	p.mu.Unlock()
	mutex.Lock()
	return mutex.Unlock
}

func (p *Provider) list(ctx context.Context, pool, id string) ([]provider.Resource, error) {
	opts := selector(pool, id)
	core := p.cfg.Client.CoreV1()
	var out []provider.Resource
	add := func(kind string, meta metav1.ObjectMeta) {
		out = append(out, provider.Resource{
			Kind: kind, Name: meta.Name, UID: string(meta.UID), Labels: meta.Labels,
		})
	}
	pods, err := core.Pods(p.cfg.Namespace).List(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("list pool pods: %w", err)
	}
	for _, pod := range pods.Items {
		add(podKind(pod), pod.ObjectMeta)
	}
	policies, err := p.cfg.Client.NetworkingV1().NetworkPolicies(p.cfg.Namespace).List(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("list pool network policies: %w", err)
	}
	for _, policy := range policies.Items {
		add(kindPolicy, policy.ObjectMeta)
	}
	secrets, err := core.Secrets(p.cfg.Namespace).List(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("list pool secrets: %w", err)
	}
	for _, secret := range secrets.Items {
		add(kindSecret, secret.ObjectMeta)
	}
	return out, nil
}

func (p *Provider) remove(ctx context.Context, r provider.Resource) error {
	uid := types.UID(r.UID)
	opts := metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	}
	var err error
	switch r.Kind {
	case kindWorkspace, kindSidecar, kindProbe:
		err = p.cfg.Client.CoreV1().Pods(p.cfg.Namespace).Delete(ctx, r.Name, opts)
	case kindPolicy:
		err = p.cfg.Client.NetworkingV1().NetworkPolicies(p.cfg.Namespace).Delete(ctx, r.Name, opts)
	case kindSecret:
		err = p.cfg.Client.CoreV1().Secrets(p.cfg.Namespace).Delete(ctx, r.Name, opts)
	default:
		return nil
	}
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
