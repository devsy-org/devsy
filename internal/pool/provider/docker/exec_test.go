package docker

import (
	"context"
	"time"

	hostdocker "github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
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

func (s *ProviderSuite) TestExecRefusesRemoteDockerHostLikeEnforcedSpawn() {
	spec, _ := s.startExecWorkspace()
	t := s.T()
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:2375")
	t.Setenv("DOCKER_CONTEXT", "")
	enforced := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	before := s.d.commands()
	spawnErr := s.p.Spawn(t.Context(), enforced)
	s.Require().ErrorIs(spawnErr, provider.ErrEgressUnsupported)

	req := provider.ExecRequest{Argv: []string{noopCommand}}
	_, err := s.p.Exec(t.Context(), spec.Pool, spec.Session, req)
	s.EqualError(err, spawnErr.Error())
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.Equal(before, s.d.commands())
	s.Zero(s.d.execClients)
}

func (s *ProviderSuite) TestExecRefusesRemoteDockerContextBeforeDaemonAccess() {
	spec, _ := s.startExecWorkspace()
	t := s.T()
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "test-remote-context")
	s.d.contextHost = "ssh://exec-remote.test"
	before := len(s.d.commands())
	_, err := s.p.Exec(t.Context(), spec.Pool, spec.Session,
		provider.ExecRequest{Argv: []string{noopCommand}})
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.ErrorContains(err, "requires a local Docker daemon with a Unix socket")
	calls := s.d.commands()
	s.Require().Len(calls, before+1)
	s.Equal([]string{nounContext, verbInspect, flagFormat}, calls[before][:3])
	s.Zero(s.d.execClients)
}

func (s *ProviderSuite) TestRemoteGuardDoesNotOpenTheRealEngineClient() {
	spec, _ := s.startExecWorkspace()
	t := s.T()
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:2375")
	t.Setenv("DOCKER_CONTEXT", "")
	original := openExecClient
	t.Cleanup(func() { openExecClient = original })
	opens := 0
	openExecClient = func(context.Context) (*hostdocker.Client, error) {
		opens++
		return nil, errInjected
	}
	s.p.docker = struct {
		Runner
		StreamRunner
	}{s.d, CLI{}}

	req := provider.ExecRequest{Argv: []string{noopCommand}}
	_, err := s.p.Exec(t.Context(), spec.Pool, spec.Session, req)
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.Zero(opens)
}

func (s *ProviderSuite) TestExecAllowsLocalDockerHostAndContext() {
	for _, selection := range []struct{ name, host, context string }{
		{name: "host", host: "unix:///tmp/test-exec-docker.sock"},
		{name: "local context", context: "test-local-context"},
	} {
		s.Run(selection.name, func() {
			s.SetupTest()
			t := s.T()
			t.Setenv("DOCKER_HOST", selection.host)
			t.Setenv("DOCKER_CONTEXT", selection.context)
			spec, _ := s.startExecWorkspace()
			result, err := s.p.Exec(t.Context(), spec.Pool, spec.Session,
				provider.ExecRequest{Argv: []string{noopCommand}})
			s.Require().NoError(err)
			s.Zero(result.ExitCode)
			s.Equal(1, s.d.execClients)
		})
	}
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
		"exec", uid, "A=" + spaced, unsetVar + "=", "--",
		"env", "-u", unsetVar, "-u", "PROXY", "--",
	}, req.Argv...), calls[len(calls)-1])
}

func (s *ProviderSuite) TestExecReportsEngineErrorsInsteadOfExitCodes() {
	spec, _ := s.startExecWorkspace()
	req := provider.ExecRequest{Argv: []string{noopCommand}}
	for _, stage := range []string{verbCreate, "attach", verbInspect} {
		s.Run(stage, func() {
			s.d.execFailAt = stage
			result, err := s.p.Exec(s.T().Context(), spec.Pool, spec.Session, req)
			s.ErrorIs(err, errInjected)
			s.ErrorContains(err, "docker exec "+stage)
			s.Zero(result.ExitCode)
			s.False(result.TimedOut)
		})
	}
}

func (s *ProviderSuite) TestExecDoesNotReportAnExitCodeForAProcessThatNeverStarted() {
	spec, _ := s.startExecWorkspace()
	s.d.execFailAt = "not started"
	req := provider.ExecRequest{Argv: []string{noopCommand}}
	result, err := s.p.Exec(s.T().Context(), spec.Pool, spec.Session, req)
	s.ErrorContains(err, "did not report a completed process")
	s.Zero(result.ExitCode)
}

func (s *ProviderSuite) TestExecReturnsExitOneForACompletedProcess() {
	spec, _ := s.startExecWorkspace()
	s.d.exec = func(context.Context) (provider.ExecResult, error) {
		return provider.ExecResult{ExitCode: 1}, nil
	}
	req := provider.ExecRequest{Argv: []string{noopCommand}}
	result, err := s.p.Exec(s.T().Context(), spec.Pool, spec.Session, req)
	s.Require().NoError(err)
	s.Equal(1, result.ExitCode)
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

func (s *ProviderSuite) TestExecStreamUsesCallerDeadlineOnlyWhenRequested() {
	spec, _ := s.startExecWorkspace()
	const requested = 2 * time.Hour
	deadline := time.Now().Add(2 * requested)
	ctx, cancel := context.WithDeadline(s.T().Context(), deadline)
	defer cancel()
	var got time.Time
	var hasDeadline bool
	req := provider.ExecRequest{Argv: []string{noopCommand}, Timeout: requested}
	for _, useCaller := range []bool{true, false} {
		s.d.exec = func(runCtx context.Context) (provider.ExecResult, error) {
			got, hasDeadline = runCtx.Deadline()
			return provider.ExecResult{}, nil
		}
		req.UseContextDeadline = useCaller
		started := time.Now()
		_, err := s.p.Exec(ctx, spec.Pool, spec.Session, req)
		s.Require().NoError(err)
		s.Require().True(hasDeadline)
		if useCaller {
			s.Equal(deadline, got)
		} else {
			const limit = time.Hour
			s.False(got.Before(started.Add(limit)))
			s.False(got.After(time.Now().Add(limit)))
		}
	}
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
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
	ws, ok := s.d.named(kindWorkspace, resourcePrefix+spec.Session+"-workspace")
	s.Require().True(ok)
	return spec, ws.id
}
