package gateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/atomicfile"
)

// failAfterRename makes writes of the policy file report a failure that
// happens after the rename already replaced it, like a failed directory sync.
// Other files are written normally.
func failAfterRename(t testing.TB) {
	t.Helper()
	orig := atomicWrite
	t.Cleanup(func() { atomicWrite = orig })
	atomicWrite = func(path string, data []byte, perm os.FileMode) error {
		if err := orig(path, data, perm); err != nil || filepath.Base(path) != policyFileName {
			return err
		}

		return &atomicfile.PostCommitError{Err: errors.New("sync parent dir: injected")}
	}
}

func (s *StoreSuite) TestPostCommitFailureIsCommitted() {
	failAfterRename(s.T())

	next, err := s.store.Update(context.Background(), func(p *Policy) (bool, error) {
		return p.SetEnabled(true), nil
	})

	s.Require().NoError(err, "the file was replaced, so the update is committed")
	s.True(next.Gateway.Enabled)
	loaded, err := s.store.Load()
	s.Require().NoError(err)
	s.True(loaded.Gateway.Enabled)
	s.Equal(next.Gateway.Generation, loaded.Gateway.Generation)
}

func (s *StoreSuite) TestFailureBeforeRenameIsNotCommitted() {
	addGrant(s)
	before, err := os.ReadFile(filepath.Join(s.dir, policyFileName)) //nolint:gosec // test temp dir
	s.Require().NoError(err)
	orig := atomicWrite
	s.T().Cleanup(func() { atomicWrite = orig })
	atomicWrite = func(string, []byte, os.FileMode) error { return errors.New("disk full") }

	_, err = s.store.Update(context.Background(), func(p *Policy) (bool, error) {
		return p.SetEnabled(true), nil
	})

	s.Require().ErrorContains(err, "disk full")
	after, err := os.ReadFile(filepath.Join(s.dir, policyFileName)) //nolint:gosec // test temp dir
	s.Require().NoError(err)
	s.Equal(string(before), string(after))
}

func (s *WorkerSuite) TestListenerMoveSurvivesPostCommitWriteError() {
	failAfterRename(s.T())
	e := newWorkerEnv(s.T())
	e.run()
	old := e.addr
	next := freeAddr(s.T())

	out := e.must(Mutation{Kind: MutConfigure, Listen: next})

	s.True(out.ViaWorker)
	assertServes(s, next, e)
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.Equal(next, p.Gateway.ListenAddress, "the file and the listener agree")
	s.NotEqual(old, p.Gateway.ListenAddress)
}

func (s *PolicySuite) TestLegacyContextNamesAreAccepted() {
	for _, name := range []string{"Café work", "プロジェクト", "My Context", "ctx.v2", "UPPER_case"} {
		p := mustPolicy(s.T())
		spec, _ := testSpec(s.T(), testUID1)
		spec.Context = name
		g, err := p.AddGrant(spec, testNow)
		s.Require().NoError(err, name)
		s.Equal(name, g.Context)
		s.Require().NoError(p.Validate(), name)
	}
}

func (s *PolicySuite) TestUnsafeContextNamesAreRejected() {
	for _, name := range []string{"", ".", "..", "../x", "a/b", `a\b`, "trailing.", "trailing ", "a\x00b"} {
		p := mustPolicy(s.T())
		spec, _ := testSpec(s.T(), testUID1)
		spec.Context = name
		_, err := p.AddGrant(spec, testNow)
		s.Require().Error(err, "%q", name)
	}
}
