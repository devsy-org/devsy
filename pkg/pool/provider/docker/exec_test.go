package docker

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	noopCommand   = ":"
	literalOption = "--faux-option"
	unsetVar      = "Z_9"
)

func (s *ProviderSuite) TestExecRefusesBeforeCallingDocker() {
	ctx := s.T().Context()
	id := s.sessionID("a")
	req := provider.ExecRequest{Argv: []string{noopCommand}}
	_, err := New(s.d).Exec(ctx, "a", id, req)
	s.ErrorIs(err, session.ErrPoolLocked)
	_, err = s.p.Exec(ctx, "bad_pool", id, req)
	s.ErrorIs(err, provider.ErrInvalidPool)
	_, err = s.p.Exec(ctx, "a", s.sessionID("b"), req)
	s.ErrorIs(err, provider.ErrInvalidSession)
	_, err = s.p.Exec(ctx, "a", id, provider.ExecRequest{})
	s.ErrorIs(err, provider.ErrInvalidExec)
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestExecRefusesForeignAndUnlabelledContainers() {
	ctx := s.T().Context()
	req := provider.ExecRequest{Argv: []string{noopCommand}}
	foreign, ws, _ := s.foreignSession()
	s.d.relabel(ws, provider.LabelRole, provider.RoleWorkspace)
	_, err := s.p.Exec(ctx, "a", foreign, req)
	s.ErrorIs(err, provider.ErrPoolRoot)
	unlabelled := s.sessionID("a")
	s.d.add(kindWorkspace, "legacy", map[string]string{
		provider.LabelPool: "a", provider.LabelSession: unlabelled,
		provider.LabelRole: provider.RoleWorkspace,
	})
	_, err = s.p.Exec(ctx, "a", unlabelled, req)
	s.ErrorIs(err, provider.ErrPoolRoot)
	s.ErrorContains(err, "root none")
}

func (s *ProviderSuite) TestExecNeverTargetsSidecarOrAnUnknownRole() {
	ctx := s.T().Context()
	id := s.sessionID("a")
	labels := labelsFor("a", id)
	s.d.add(kindSidecar, "sidecar", labels)
	s.d.add(kindWorkspace, "roleless", labels)
	req := provider.ExecRequest{Argv: []string{noopCommand}}
	_, err := s.p.Exec(ctx, "a", id, req)
	s.ErrorIs(err, provider.ErrNotFound)
	for _, args := range s.d.commands() {
		s.NotEqual("exec", args[0])
	}
}

func (s *ProviderSuite) TestExecPassesArgumentsAndEnvToTheWorkspace() {
	spec, uid := s.startExecWorkspace()
	s.d.add(kindSidecar, "sidecar", labelsFor(spec.Pool, spec.Session))
	req := provider.ExecRequest{
		Argv:  []string{"printf", "%s", spaced, shellBait, literalOption, ""},
		Env:   map[string]string{unsetVar: "", "A": spaced},
		Unset: []string{unsetVar, "PROXY"},
	}
	_, err := s.p.Exec(s.T().Context(), spec.Pool, spec.Session, req)
	s.Require().NoError(err)
	calls := s.d.commands()
	s.Equal(append([]string{
		"exec", "-e", "A=" + spaced, "-e", unsetVar + "=", "--", uid,
		"env", "-u", unsetVar, "-u", "PROXY", "--",
	}, req.Argv...), calls[len(calls)-1])
}

func (s *ProviderSuite) TestExecTimesOutWithPartialOutput() {
	spec, _ := s.startExecWorkspace()
	s.d.exec = func(ctx context.Context) (provider.ExecResult, error) {
		<-ctx.Done()
		return provider.ExecResult{Stdout: []byte("partial")}, ctx.Err()
	}
	req := provider.ExecRequest{Argv: []string{noopCommand}, Timeout: 25 * time.Millisecond}
	result, err := s.p.Exec(s.T().Context(), spec.Pool, spec.Session, req)
	s.Require().NoError(err)
	s.True(result.TimedOut)
	s.Equal("partial", string(result.Stdout))
}

func (s *ProviderSuite) TestExecReleasesSessionLockBeforeTheCommandAndHonorsCallerCancel() {
	spec, _ := s.startExecWorkspace()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	s.d.exec = func(runCtx context.Context) (provider.ExecResult, error) {
		unlock, err := s.p.locks.lock(runCtx, spec.Session)
		if err != nil {
			return provider.ExecResult{}, err
		}
		unlock()
		cancel()
		return provider.ExecResult{}, runCtx.Err()
	}
	req := provider.ExecRequest{Argv: []string{noopCommand}, Timeout: time.Second}
	result, err := s.p.Exec(ctx, spec.Pool, spec.Session, req)
	s.ErrorIs(err, context.Canceled)
	s.False(result.TimedOut)
}

func (s *ProviderSuite) startExecWorkspace() (provider.Spec, string) {
	s.T().Helper()
	spec := s.spec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session))
	ws, ok := s.d.named(kindWorkspace, resourcePrefix+spec.Session+"-workspace")
	s.Require().True(ok)
	return spec, ws.id
}
