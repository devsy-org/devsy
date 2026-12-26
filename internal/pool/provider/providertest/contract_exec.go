package providertest

import (
	"context"
	"errors"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

const execCommand = "true"

func (s *contractSuite) TestExecRejectsInvalidRequests() {
	spec := s.spec(contractPool)
	for name, req := range map[string]provider.ExecRequest{
		"no argv":         {},
		"empty command":   {Argv: []string{""}},
		"option":          {Argv: []string{"--privileged"}},
		"nul in command":  {Argv: []string{"tr\x00ue"}},
		"nul in argument": {Argv: []string{execCommand, "x\x00y"}},
		"env name":        {Argv: []string{execCommand}, Env: map[string]string{"a=b": "c"}},
		"env value":       {Argv: []string{execCommand}, Env: map[string]string{"a": "b\x00c"}},
		"unset name":      {Argv: []string{execCommand}, Unset: []string{"-i"}},
		"stdin too large": {Argv: []string{execCommand}, Stdin: make([]byte, provider.MaxExecStdin+1)},
		"ambiguous unset": {Argv: []string{"a=b", execCommand}, Unset: []string{"VAR"}},
		"path and unset": {
			Argv: []string{execCommand}, Unset: []string{"VAR"},
			Env: map[string]string{"PATH": "/nonexistent"},
		},
	} {
		s.Run(name, func() {
			_, err := s.p.Exec(s.T().Context(), spec.Pool, spec.Session, req)
			s.ErrorIs(err, provider.ErrInvalidExec)
		})
	}
}

func (s *contractSuite) TestExecValidatesPoolAndSession() {
	req := provider.ExecRequest{Argv: []string{execCommand}}
	spec := s.spec(contractPool)
	_, err := s.p.Exec(s.T().Context(), "bad_pool", spec.Session, req)
	s.ErrorIs(err, provider.ErrInvalidPool)
	for _, id := range s.invalidSessionIDs() {
		_, err := s.p.Exec(s.T().Context(), spec.Pool, id, req)
		s.ErrorIs(err, provider.ErrInvalidSession)
	}
}

func (s *contractSuite) TestExecRequiresRunningWorkspace() {
	req := provider.ExecRequest{Argv: []string{execCommand}}
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	_, err := s.p.Exec(ctx, spec.Pool, spec.Session, req)
	s.ErrorIs(err, provider.ErrNotFound)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	_, err = s.p.Exec(ctx, spec.Pool, spec.Session, req)
	s.ErrorIs(err, provider.ErrNotRunning)
}

func (s *contractSuite) TestExecCancellationDuringLookup() {
	spec := s.spec(contractPool)
	req := provider.ExecRequest{Argv: []string{execCommand}}
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	s.harness.OnNextCall(s.T(), s.p, cancel)
	_, err := s.p.Exec(ctx, spec.Pool, spec.Session, req)
	s.ErrorIs(err, context.Canceled)
}

func (s *contractSuite) TestExecScriptedResultsAndErrors() {
	if s.harness.ScriptExec == nil {
		s.T().Skip("the backend cannot script exec outcomes")
	}
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}))
	req := provider.ExecRequest{
		Argv:      []string{execCommand},
		Stdin:     []byte{},
		MaxStdout: 3,
		MaxStderr: 4,
	}
	s.harness.ScriptExec(s.p, provider.ExecResult{
		ExitCode: 7, Stdout: []byte("oldout"), Stderr: []byte("olderr!"),
	}, nil)
	result, err := s.p.Exec(ctx, spec.Pool, spec.Session, req)
	s.Require().NoError(err)
	s.Equal(provider.ExecResult{
		ExitCode: 7, Stdout: []byte("out"), Stderr: []byte("err!"),
		StdoutTruncated: true, StderrTruncated: true,
	}, result)
	failure := errors.New("command could not start")
	s.harness.ScriptExec(s.p, provider.ExecResult{}, failure)
	_, err = s.p.Exec(ctx, spec.Pool, spec.Session, req)
	s.ErrorIs(err, failure)
}
