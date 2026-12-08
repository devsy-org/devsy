package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/stretchr/testify/suite"
)

type StoreSuite struct {
	suite.Suite
	dir   string
	store *Store
}

func TestStoreSuite(t *testing.T) {
	suite.Run(t, new(StoreSuite))
}

func (s *StoreSuite) SetupTest() {
	s.dir = filepath.Join(s.T().TempDir(), "gw")
	store, err := Open(s.dir)
	s.Require().NoError(err)
	s.store = store
}

func (s *StoreSuite) TestLoadMissing() {
	_, err := s.store.Load()
	s.Require().ErrorIs(err, ErrNoPolicy)
}

func (s *StoreSuite) TestUpdateRoundTrip() {
	g := addGrant(s)
	p, err := s.store.Load()
	s.Require().NoError(err)
	s.Require().Len(p.Grants, 1)
	s.Equal(g.ID, p.Grants[0].ID)
	s.False(p.Gateway.Enabled)
}

func (s *StoreSuite) TestUnchangedUpdateSkipsWrite() {
	addGrant(s)
	before, err := os.Stat(filepath.Join(s.dir, policyFileName))
	s.Require().NoError(err)
	_, err = s.store.Update(context.Background(), func(*Policy) (bool, error) { return false, nil })
	s.Require().NoError(err)
	after, err := os.Stat(filepath.Join(s.dir, policyFileName))
	s.Require().NoError(err)
	s.True(os.SameFile(before, after))
}

func (s *StoreSuite) TestFailedUpdateKeepsPolicy() {
	addGrant(s)
	raw, err := os.ReadFile(filepath.Join(s.dir, policyFileName))
	s.Require().NoError(err)

	_, err = s.store.Update(context.Background(), func(p *Policy) (bool, error) {
		p.Gateway.ListenAddress = testReserved

		return true, nil
	})
	s.Require().Error(err, "invalid policy must not be written")

	_, err = s.store.Update(context.Background(), func(p *Policy) (bool, error) {
		p.Gateway.Enabled = true

		return true, os.ErrInvalid
	})
	s.Require().Error(err)

	again, err := os.ReadFile(filepath.Join(s.dir, policyFileName))
	s.Require().NoError(err)
	s.Equal(string(raw), string(again))
}

func (s *StoreSuite) TestRejectsBadFiles() {
	addGrant(s)
	path := filepath.Join(s.dir, policyFileName)
	good, err := os.ReadFile(path) //nolint:gosec // test temp dir
	s.Require().NoError(err)

	var raw map[string]any
	s.Require().NoError(json.Unmarshal(good, &raw))
	raw["schemaVersion"] = 2
	cases := map[string][]byte{
		"future schema": mustJSON(s.T(), raw),
		"garbage":       []byte("not json"),
		"trailing":      append(append([]byte{}, good...), []byte(`{"x":1}`)...),
		"stray bracket": append(append([]byte{}, good...), []byte(` ]`)...),
		"stray brace":   append(append([]byte{}, good...), []byte(` }`)...),
		"unknown field": []byte(
			strings.Replace(string(good), `"schemaVersion"`, `"extra": 1, "schemaVersion"`, 1),
		),
		"oversize": append(
			append([]byte{}, good...),
			[]byte(strings.Repeat(" ", MaxPolicyBytes))...),
	}
	for name, data := range cases {
		s.Require().NoError(os.WriteFile(path, data, 0o600), name)
		_, err := s.store.Load()
		s.Error(err, name)
	}
}

func (s *StoreSuite) TestRejectsMalformedStoredKey() {
	addGrant(s)
	path := filepath.Join(s.dir, policyFileName)
	good, err := os.ReadFile(path) //nolint:gosec // test temp dir
	s.Require().NoError(err)
	var p Policy
	s.Require().NoError(json.Unmarshal(good, &p))
	p.Grants[0].PublicKey = "ssh-ed25519 AAAA"
	s.Require().NoError(os.WriteFile(path, mustJSON(s.T(), p), 0o600))
	_, err = s.store.Load()
	s.Require().Error(err)
}

func (s *StoreSuite) TestRejectsSymlinkedPolicy() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("symlink creation needs privileges on Windows")
	}
	addGrant(s)
	path := filepath.Join(s.dir, policyFileName)
	target := filepath.Join(s.T().TempDir(), "elsewhere.json")
	data, err := os.ReadFile(path) //nolint:gosec // test temp dir
	s.Require().NoError(err)
	s.Require().NoError(os.WriteFile(target, data, 0o600)) //nolint:gosec // test temp dir
	s.Require().NoError(os.Remove(path))
	s.Require().NoError(os.Symlink(target, path))

	_, err = s.store.Load()
	s.Require().Error(err)
	s.Contains(err.Error(), "symbolic link")

	_, err = s.store.Update(context.Background(), func(p *Policy) (bool, error) {
		return p.SetEnabled(true), nil
	})
	s.Require().Error(err, "a write must not follow or replace a redirect silently")
}

func (s *StoreSuite) TestRejectsSymlinkedDirectory() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("symlink creation needs privileges on Windows")
	}
	base := s.T().TempDir()
	target := filepath.Join(base, "real")
	s.Require().NoError(os.Mkdir(target, 0o700))
	link := filepath.Join(base, "link")
	s.Require().NoError(os.Symlink(target, link))
	_, err := Open(link)
	s.Require().Error(err)
}

func (s *StoreSuite) TestPermissions() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("mode bits are not meaningful on Windows")
	}
	addGrant(s)
	_, err := s.store.HostKey()
	s.Require().NoError(err)
	s.Require().NoError(s.store.SaveWorker(WorkerState{GatewayID: "x", Status: WorkerStarting}))

	info, err := os.Stat(s.dir)
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o700), info.Mode().Perm())
	for _, name := range []string{policyFileName, hostKeyFileName, workerFileName} {
		info, err := os.Stat(filepath.Join(s.dir, name))
		s.Require().NoError(err, name)
		s.Equal(os.FileMode(0o600), info.Mode().Perm(), name)
	}
}

func (s *StoreSuite) TestLooseDirectoryIsTightened() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("mode bits are not meaningful on Windows")
	}
	s.Require().NoError(os.Chmod(s.dir, 0o755)) //nolint:gosec // exercising tightening
	_, err := Open(s.dir)
	s.Require().NoError(err)
	info, err := os.Stat(s.dir)
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o700), info.Mode().Perm())
}

func (s *StoreSuite) TestConcurrentUpdatesAreSerialized() {
	const workers = 8
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			spec, _ := testSpec(s.T(), fmt.Sprintf("uid-%d", i))
			_, err := s.store.Update(context.Background(), func(p *Policy) (bool, error) {
				_, addErr := p.AddGrant(spec, testNow)

				return addErr == nil, addErr
			})
			s.NoError(err)
		})
	}
	wg.Wait()
	p, err := s.store.Load()
	s.Require().NoError(err)
	s.Len(p.Grants, workers, "no update may be lost")
}

func (s *StoreSuite) TestHostKeyIsStable() {
	first, err := s.store.HostKeyInfo()
	s.Require().NoError(err)
	reopened, err := Open(s.dir)
	s.Require().NoError(err)
	second, err := reopened.HostKeyInfo()
	s.Require().NoError(err)
	s.Equal(first, second)
	s.True(strings.HasPrefix(first.Line, "ssh-ed25519 "))
	s.NotContains(first.Line, "PRIVATE")
}

func (s *StoreSuite) TestConcurrentHostKeyCreationYieldsOneKey() {
	var wg sync.WaitGroup
	fps := make([]string, 6)
	for i := range fps {
		wg.Go(func() {
			info, err := s.store.HostKeyInfo()
			s.NoError(err)
			fps[i] = info.Fingerprint
		})
	}
	wg.Wait()
	for _, fp := range fps {
		s.Equal(fps[0], fp)
	}
}

func (s *StoreSuite) TestWorkerStateRoundTrip() {
	ws, err := s.store.LoadWorker()
	s.Require().NoError(err)
	s.Nil(ws)

	in := WorkerState{
		GatewayID: "abc", AppliedGeneration: 7, Status: WorkerListening,
		ListenAddress: "127.0.0.1:22022", Process: command.ProcessRef{PID: 42},
	}
	s.Require().NoError(s.store.SaveWorker(in))
	out, err := s.store.LoadWorker()
	s.Require().NoError(err)
	s.Require().NotNil(out)
	s.Equal(uint64(7), out.AppliedGeneration)
	s.Equal(42, out.Process.PID)
	s.Equal(SchemaVersion, out.SchemaVersion)
}

func mustJSON(t testing.TB, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return data
}

func addGrant(s *StoreSuite) Grant {
	spec, _ := testSpec(s.T(), testUID1)
	var g Grant
	_, err := s.store.Update(context.Background(), func(p *Policy) (bool, error) {
		var addErr error
		g, addErr = p.AddGrant(spec, testNow)

		return addErr == nil, addErr
	})
	s.Require().NoError(err)

	return g
}

func (s *StoreSuite) TestPolicyAtTheSizeLimitCountsTheFinalNewline() {
	addGrant(s)
	p, err := s.store.Load()
	s.Require().NoError(err)
	data, err := json.MarshalIndent(p, "", "  ")
	s.Require().NoError(err)
	// Grow one field so the indented JSON is exactly MaxPolicyBytes: the
	// trailing newline then makes the file one byte over the readable limit.
	pad := MaxPolicyBytes - len(data)
	s.Require().Positive(pad)
	p.Grants[0].WorkspaceID = strings.Repeat("w", pad+len(p.Grants[0].WorkspaceID))
	exact, err := json.MarshalIndent(p, "", "  ")
	s.Require().NoError(err)
	s.Require().Equal(MaxPolicyBytes, len(exact))

	err = s.store.write(p)

	s.Require().ErrorContains(err, "would exceed")
	_, err = s.store.Load()
	s.Require().NoError(err, "the stored policy stays readable")
}

func (s *StoreSuite) TestHostKeyRereadErrorDoesNotReplaceExistingKey() {
	first, err := s.store.HostKeyInfo()
	s.Require().NoError(err)
	path := filepath.Join(s.dir, hostKeyFileName)
	before, err := os.ReadFile(path) //nolint:gosec // test temp dir
	s.Require().NoError(err)
	s.Require().NoError(os.WriteFile(path, []byte("not a key"), 0o600))

	// The path a caller takes after losing the creation race to another process.
	_, err = s.store.createHostKey()

	s.Require().Error(err, "an unreadable key is reported, not regenerated")
	after, err := os.ReadFile(path) //nolint:gosec // test temp dir
	s.Require().NoError(err)
	s.Equal("not a key", string(after))
	s.NotEmpty(before)
	s.NotEmpty(first.Fingerprint)
}
