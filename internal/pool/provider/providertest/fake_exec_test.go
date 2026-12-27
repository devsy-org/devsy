package providertest

import (
	"context"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

func (s *FakeSuite) TestExecLookupIsOutsideTheCommandTimeout() {
	f := new(Fake)
	req := provider.ExecRequest{Argv: []string{execCommand}, Timeout: time.Millisecond}
	f.SetHook(func(context.Context, Call) {
		<-time.After(2 * req.Timeout)
	})
	result, err := f.Exec(s.T().Context(), exampleSpec.Pool, exampleSpec.Session, req)
	s.ErrorIs(err, provider.ErrNotFound)
	s.False(result.TimedOut)
}

func (s *FakeSuite) TestExecDoesNotConsumeScriptUntilTheWorkspaceIsRunning() {
	f := new(Fake)
	ctx := s.T().Context()
	pool, id := exampleSpec.Pool, exampleSpec.Session
	req := provider.ExecRequest{Argv: []string{execCommand}}
	f.QueueExec(provider.ExecResult{ExitCode: 7}, nil)
	f.QueueExec(provider.ExecResult{TimedOut: true}, nil)
	f.Add(provider.Resource{Kind: sidecarKind, Name: "enforcer", Labels: map[string]string{
		provider.LabelPool: pool, provider.LabelSession: id,
	}})
	_, err := f.Exec(ctx, pool, id, req)
	s.ErrorIs(err, provider.ErrNotFound)
	f.Add(provider.Resource{Kind: workspaceKind, Name: id, Labels: map[string]string{
		provider.LabelPool:    pool,
		provider.LabelSession: id,
		provider.LabelRole:    provider.RoleWorkspace,
	}})
	_, err = f.Exec(ctx, pool, id, req)
	s.ErrorIs(err, provider.ErrNotRunning)
	s.Require().NoError(f.Start(ctx, pool, id, provider.StartOptions{}))
	result, err := f.Exec(ctx, pool, id, req)
	s.Require().NoError(err)
	s.Equal(7, result.ExitCode)
	result, err = f.Exec(ctx, pool, id, req)
	s.Require().NoError(err)
	s.True(result.TimedOut)
	s.Equal(Call{Method: MethodExec, Pool: pool, Session: id}, f.Calls()[4])
}

func (s *FakeSuite) TestExecRefusesStoppedReplacement() {
	f := new(Fake)
	ctx := s.T().Context()
	pool, id := exampleSpec.Pool, exampleSpec.Session
	s.Require().NoError(f.Spawn(ctx, exampleSpec))
	s.Require().NoError(f.Start(ctx, pool, id, provider.StartOptions{}))
	for _, r := range f.Snapshot() {
		if r.Kind == workspaceKind {
			r.UID = ""
			f.Add(r)
		}
	}
	_, err := f.Exec(ctx, pool, id, provider.ExecRequest{Argv: []string{execCommand}})
	s.ErrorIs(err, provider.ErrNotRunning)
}
