package docker

import (
	"context"
	"errors"
	"net/netip"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types/container"
)

type probeProcessRunner interface {
	RunProbe(context.Context, string, StreamRequest) (provider.ExecResult, error)
}

func (p *Provider) verifyProbe(
	ctx context.Context, start enforcedStart, network workspaceNetwork,
) (provider.PolicyVerdict, error) {
	host, err := p.probeHost(ctx)
	if err != nil {
		return provider.PolicyVerdict{}, err
	}
	sidecar, err := p.inspectContainer(ctx, start.sidecar.UID)
	if err != nil {
		return provider.PolicyVerdict{}, err
	}
	spec := provider.Spec{
		Pool: start.scope.pool, Session: start.scope.session, Image: sidecar.Image,
	}
	if !validImageID(spec.Image) {
		return provider.PolicyVerdict{}, provider.ErrInvalidImage
	}
	var cleanupErr error
	run := func(ctx context.Context, req provider.ExecRequest) (provider.ExecResult, error) {
		result, err := p.runProbeContainer(ctx, spec, network, req)
		if errors.Is(err, ErrReclaimIncomplete) {
			cleanupErr = err
		}
		return result, err
	}
	v, err := probe.RunWith(ctx, run, probe.RunOptions{
		Pool: spec.Pool, Session: spec.Session, Host: host, BinaryPath: sidecarBinary,
		Proxy: netip.AddrPortFrom(network.addr, proxyPort),
	})
	verdict := provider.PolicyVerdict{Result: v.Status, Violations: v.FailedChecks}
	return verdict, errors.Join(err, cleanupErr)
}

func (p *Provider) runProbeContainer(
	ctx context.Context, spec provider.Spec, network workspaceNetwork, req provider.ExecRequest,
) (_ provider.ExecResult, err error) {
	runner, ok := p.docker.(probeProcessRunner)
	if !ok {
		return provider.ExecResult{}, errors.New("docker runner does not support a bounded probe")
	}
	root, err := p.poolRoot(spec.Pool)
	if err != nil {
		return provider.ExecResult{}, err
	}
	args, err := egressContainerCreateArgs(
		spec,
		network,
		root,
		egressProcess{role: kindProbe, argv: req.Argv},
	)
	if err != nil {
		return provider.ExecResult{}, err
	}
	id, err := p.createEgressContainer(ctx, args)
	defer func() {
		err = errors.Join(err, p.cleanupProbe(ctx, spec, root, id))
	}()
	if err != nil {
		return provider.ExecResult{}, err
	}
	run, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	// The dialer uses direct sockets, so it never consults the inherited proxy env.
	return runner.RunProbe(
		run,
		id,
		StreamRequest{MaxStdout: req.MaxStdout, MaxStderr: req.MaxStderr},
	)
}

func (p *Provider) cleanupProbe(ctx context.Context, spec provider.Spec, root, id string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.bound)
	defer cancel()
	if id != "" {
		if err := p.remove(cleanup, kinds[0], id); err != nil {
			return errors.Join(ErrReclaimIncomplete, err)
		}
		return nil
	}
	// A create that returned no ID may still have landed in the daemon.
	s := scope{pool: spec.Pool, session: spec.Session, labels: map[string]string{
		provider.LabelRole: kindProbe, provider.LabelRoot: root,
	}}
	if err := p.sweepUntilQuiet(cleanup, s, kinds[:1]); err != nil {
		return errors.Join(ErrReclaimIncomplete, err)
	}
	return nil
}

func (CLI) RunProbe(
	ctx context.Context, id string, req StreamRequest,
) (out provider.ExecResult, err error) {
	cli, err := openExecClient(ctx)
	if err != nil {
		return out, err
	}
	stop := context.AfterFunc(ctx, func() { _ = cli.Abort() })
	defer stop()
	defer func() { err = errors.Join(err, closeExecClient(ctx, cli), ctx.Err()) }()
	attach, err := cli.ContainerAttach(
		ctx,
		id,
		container.AttachOptions{Stream: true, Stdout: true, Stderr: true},
	)
	if err != nil {
		return out, err
	}
	defer attach.Close()
	if err := cli.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return out, err
	}
	out, err = readExecOutput(ctx, attach, req)
	if err != nil {
		return out, err
	}
	status, failed := cli.ContainerWait(ctx, id, container.WaitConditionNotRunning)
	select {
	case state := <-status:
		if state.Error != nil {
			return out, errors.New("docker probe wait reported an error")
		}
		out.ExitCode = int(state.StatusCode)
		return out, nil
	case err := <-failed:
		return out, err
	}
}

func validImageID(id string) bool {
	hash, ok := strings.CutPrefix(id, "sha256:")
	return ok && validID(hash)
}
