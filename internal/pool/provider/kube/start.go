package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"github.com/devsy-org/devsy/internal/pool/egress/relay"
	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/pool/provider"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (p *Provider) Spawn(ctx context.Context, spec provider.Spec) error {
	if err := checkSession(ctx, spec.Pool, spec.Session); err != nil {
		return err
	}
	if err := checkSpec(spec); err != nil {
		return err
	}
	defer p.lock(spec.Session)()
	existing, err := p.list(ctx, spec.Pool, spec.Session)
	if err != nil {
		return err
	}
	if len(existing) != 0 {
		return provider.ErrExists
	}
	if err := p.create(ctx, spec); err != nil {
		cleanup := context.WithoutCancel(ctx)
		return errors.Join(err, p.sweep(cleanup, spec.Pool, spec.Session,
			func(provider.Resource) bool { return true }))
	}
	return nil
}

func checkSpec(spec provider.Spec) error {
	if spec.Egress == nil {
		return provider.ErrEgressUnsupported
	}
	if err := errors.Join(
		provider.CheckImage(spec.Image), provider.CheckImage(spec.Egress.Image),
	); err != nil {
		return err
	}
	if !spec.Limits.WithDefaults().Valid() {
		return errors.New("workspace limits are not valid")
	}
	return nil
}

func (p *Provider) create(ctx context.Context, spec provider.Spec) error {
	secret, err := p.secret(spec)
	if err != nil {
		return err
	}
	_, err = p.cfg.Client.CoreV1().Secrets(p.cfg.Namespace).
		Create(ctx, secret, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("create pool session secret: %w", err)
	}
	policies := p.cfg.Client.NetworkingV1().NetworkPolicies(p.cfg.Namespace)
	for _, policy := range p.policies(spec.Pool, spec.Session) {
		if _, err := policies.Create(ctx, policy, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("create pool network policy: %w", err)
		}
	}
	return nil
}

func (p *Provider) sessionSpec(ctx context.Context, pool, id string) (sessionSpec, error) {
	var spec sessionSpec
	secret, err := p.cfg.Client.CoreV1().Secrets(p.cfg.Namespace).
		Get(ctx, objectName(id, "config"), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return spec, provider.ErrNotFound
	}
	if err != nil {
		return spec, err
	}
	if secret.Labels[provider.LabelPool] != pool || secret.Labels[provider.LabelSession] != id {
		return spec, provider.ErrNotFound
	}
	if err := json.Unmarshal(secret.Data[sessionKey], &spec); err != nil {
		return spec, errors.New("decode pool session config")
	}
	return spec, nil
}

func (p *Provider) Start(
	ctx context.Context, pool, id string, opts provider.StartOptions,
) error {
	if err := checkSession(ctx, pool, id); err != nil {
		return err
	}
	if opts.Policy == nil {
		return provider.ErrPolicyRecorderRequired
	}
	defer p.lock(id)()
	spec, err := p.sessionSpec(ctx, pool, id)
	if err != nil {
		return err
	}
	return p.startStopped(ctx, sessionRef{pool, id, spec}, opts.Policy)
}

func (p *Provider) startStopped(
	ctx context.Context, s sessionRef, record provider.PolicyRecorder,
) error {
	job, err := p.getPod(ctx, objectName(s.id, ""))
	switch {
	case err == nil && job.Status.Phase == corev1.PodRunning:
		return nil
	case err == nil:
		return fmt.Errorf("%w: reclaim the session before starting it again",
			provider.ErrEnforcerUnavailable)
	case !apierrors.IsNotFound(err):
		return err
	}
	if err := p.startJob(ctx, s, record); err != nil {
		cleanup := context.WithoutCancel(ctx)
		return errors.Join(err, p.tearDown(cleanup, s.pool, s.id, isPod))
	}
	return nil
}

func isPod(r provider.Resource) bool {
	return r.Kind == kindWorkspace || r.Kind == kindSidecar || r.Kind == kindProbe
}

type sessionRef struct {
	pool, id string
	spec     sessionSpec
}

func (p *Provider) startJob(
	ctx context.Context, s sessionRef, record provider.PolicyRecorder,
) error {
	proxy, err := p.startProxy(ctx, s)
	if err != nil {
		return errors.Join(provider.ErrEnforcerUnavailable, err)
	}
	if err := p.verify(ctx, s, proxy, record); err != nil {
		return err
	}
	if _, err := p.runPod(
		ctx,
		p.jobPod(s.pool, s.id, s.spec, proxy),
		corev1.PodRunning,
	); err != nil {
		failed, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
		defer cancel()
		return errors.Join(err, record(failed, provider.PolicyVerdict{Result: probe.Failed}))
	}
	return nil
}

func (p *Provider) startProxy(ctx context.Context, s sessionRef) (netip.Addr, error) {
	pod, err := p.runPod(ctx, p.proxyPod(s.pool, s.id, s.spec), corev1.PodRunning)
	if err != nil {
		return netip.Addr{}, err
	}
	addr, err := netip.ParseAddr(pod.Status.PodIP)
	if err != nil || !addr.Is4() || !addr.IsPrivate() {
		return netip.Addr{}, errors.New("the proxy pod needs a private IPv4 address")
	}
	p.startRelay(s.id, pod.Name)
	if p.cfg.Ready == nil {
		return netip.Addr{}, errors.New("no egress readiness check is configured")
	}
	ready, cancel := context.WithTimeout(ctx, p.cfg.ReadyTimeout)
	defer cancel()
	if err := p.cfg.Ready(ready, s.id); err != nil {
		return netip.Addr{}, fmt.Errorf("the proxy did not become ready: %w", err)
	}
	return addr, nil
}

func (p *Provider) startRelay(id, pod string) {
	p.stopRelay(id)
	socket := p.socketPath(id)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		relay.Bridge(ctx, socket, p.relayDialer(pod))
	}()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.relays[id] = func() {
		cancel()
		<-done
	}
}

func (p *Provider) stopRelay(id string) {
	p.mu.Lock()
	stop := p.relays[id]
	delete(p.relays, id)
	p.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (p *Provider) verify(
	ctx context.Context, s sessionRef, proxy netip.Addr, record provider.PolicyRecorder,
) error {
	verdict, err := p.probe(ctx, s, netip.AddrPortFrom(proxy, proxyPort))
	if err != nil {
		return errors.Join(provider.ErrEnforcerUnavailable, err)
	}
	if err := record(ctx, provider.PolicyVerdict{
		Result: verdict.Status, Violations: verdict.FailedChecks,
	}); err != nil {
		return err
	}
	if verdict.Status != probe.OK {
		return fmt.Errorf("%w: %v; the cluster's network plugin must enforce NetworkPolicy",
			provider.ErrPolicyFailed, verdict.FailedChecks)
	}
	return nil
}

func (p *Provider) probe(
	ctx context.Context, s sessionRef, proxy netip.AddrPort,
) (probe.Verdict, error) {
	pod, err := p.runPod(ctx, p.probePod(s.pool, s.id, s.spec, proxy), corev1.PodSucceeded)
	if err != nil {
		return probe.Verdict{}, err
	}
	out, err := p.cfg.Transport.Logs(ctx, pod.Name)
	if err != nil {
		return probe.Verdict{}, fmt.Errorf("read egress probe report: %w", err)
	}
	if err := p.sweep(ctx, s.pool, s.id, func(r provider.Resource) bool {
		return r.Kind == kindProbe
	}); err != nil {
		return probe.Verdict{}, err
	}
	return judge(out), nil
}

func judge(out []byte) probe.Verdict {
	report, err := probe.Parse(provider.ExecResult{Stdout: out})
	if err != nil {
		return probe.Verdict{Status: probe.Failed}
	}
	return probe.Judge(report, probe.Host{Isolated: true})
}

func (p *Provider) getPod(ctx context.Context, name string) (*corev1.Pod, error) {
	return p.cfg.Client.CoreV1().Pods(p.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
}

func (p *Provider) runPod(
	ctx context.Context, pod *corev1.Pod, want corev1.PodPhase,
) (*corev1.Pod, error) {
	_, err := p.cfg.Client.CoreV1().Pods(p.cfg.Namespace).Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("create pod %s: %w", pod.Name, err)
	}
	ctx, cancel := context.WithTimeout(ctx, p.cfg.ReadyTimeout)
	defer cancel()
	var reason string
	for {
		got, err := p.getPod(ctx, pod.Name)
		if err != nil {
			return nil, fmt.Errorf("read pod %s: %w", pod.Name, err)
		}
		if got.Status.Phase == want {
			return got, nil
		}
		if ended(got.Status.Phase) {
			return nil, fmt.Errorf("pod %s ended early: %s", pod.Name, waitingReason(got))
		}
		reason = waitingReason(got)
		if err := pause(ctx); err != nil {
			return nil, fmt.Errorf("pod %s did not start (%s): %w", pod.Name, reason, err)
		}
	}
}

func ended(phase corev1.PodPhase) bool {
	return phase == corev1.PodFailed || phase == corev1.PodSucceeded
}

func waitingReason(pod *corev1.Pod) string {
	for _, status := range pod.Status.ContainerStatuses {
		switch {
		case status.State.Waiting != nil:
			return status.State.Waiting.Reason + " " + status.State.Waiting.Message
		case status.State.Terminated != nil:
			return status.State.Terminated.Reason + " " + status.State.Terminated.Message
		}
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Status != corev1.ConditionTrue && condition.Message != "" {
			return condition.Message
		}
	}
	return string(pod.Status.Phase)
}
