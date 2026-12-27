package gateway

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"golang.org/x/crypto/ssh"
)

type PolicySuite struct {
	suite.Suite
}

func TestPolicySuite(t *testing.T) {
	suite.Run(t, new(PolicySuite))
}

func (s *PolicySuite) TestListenAddress() {
	good := []string{
		"127.0.0.1:22022",
		testWildAddr,
		"[::1]:4000",
		"192.168.1.20:65535",
		"10.0.0.1:1024",
	}
	for _, addr := range good {
		_, err := ParseListenAddress(addr)
		s.NoError(err, addr)
	}
	bad := []string{
		"", "22022", "localhost:22022", testReserved, "127.0.0.1:22",
		"127.0.0.1:1023", "127.0.0.1:65536", "127.0.0.1:0", "fe80::1%eth0:3000", "example.com:4000",
	}
	for _, addr := range bad {
		_, err := ParseListenAddress(addr)
		s.Error(err, addr)
	}
}

func (s *PolicySuite) TestAdvertisedHost() {
	for _, host := range []string{"", "devbox.example.net", "192.168.1.20", "2001:db8::1", "box"} {
		s.NoError(ValidateAdvertisedHost(host), host)
	}
	bad := []string{
		"0.0.0.0",
		"::",
		"host:22",
		"fe80::1%eth0",
		"a b",
		"-bad.example",
		"a..b",
		"user@host",
		"x/y",
		strings.Repeat("a", 64) + ".example",
	}
	for _, host := range bad {
		s.Error(ValidateAdvertisedHost(host), host)
	}
}

func (s *PolicySuite) TestConfigureKeepsPolicyOnBadInput() {
	p := mustPolicy(s.T())
	gen := p.Gateway.Generation

	s.Require().Error(p.Configure(testReserved, ""))
	s.Require().Error(p.Configure("", "0.0.0.0"))
	s.Equal(DefaultListenAddress, p.Gateway.ListenAddress)
	s.Equal(gen, p.Gateway.Generation)

	s.Require().NoError(p.Configure("192.168.1.20:22022", "devbox.example.net"))
	s.Equal(gen+1, p.Gateway.Generation)
	s.Require().NoError(p.Configure("192.168.1.20:22022", ""))
	s.Equal(gen+1, p.Gateway.Generation, "no-op configure must not bump the generation")
}

func (s *PolicySuite) TestAddGrantValidation() {
	p := mustPolicy(s.T())
	spec, _ := testSpec(s.T(), testUID1)

	root := spec
	root.Identity.User = testRoot
	_, err := p.AddGrant(root, testNow)
	s.Require().Error(err)

	zero := spec
	zero.Identity.UID = 0
	_, err = p.AddGrant(zero, testNow)
	s.Require().Error(err)

	noGID := spec
	noGID.Identity.GID = 0
	_, err = p.AddGrant(noGID, testNow)
	s.Require().Error(err)

	badKey := spec
	badKey.PublicKey = "ssh-ed25519 not-base64"
	_, err = p.AddGrant(badKey, testNow)
	s.Require().Error(err)

	noLabel := spec
	noLabel.Label = ""
	_, err = p.AddGrant(noLabel, testNow)
	s.Require().Error(err)

	s.Empty(p.Grants)
	s.Empty(p.Workspaces)
}

func (s *PolicySuite) TestAddGrantDoesNotEnableWorkspace() {
	p := mustPolicy(s.T())
	spec, signer := testSpec(s.T(), testUID1)
	g, err := p.AddGrant(spec, testNow)
	s.Require().NoError(err)
	s.True(ValidGrantID(g.ID))

	w, ok := p.FindWorkspace(testContext, testUID1)
	s.Require().True(ok)
	s.False(w.Enabled)

	p.SetEnabled(true)
	_, err = p.Authorize(g.ID, signer.PublicKey())
	assertDenied(s, err, DenyWorkspaceDisabled)
}

func (s *PolicySuite) TestDuplicateGrantAndSameKeyTwoWorkspaces() {
	p := mustPolicy(s.T())
	spec, _ := testSpec(s.T(), testUID1)
	_, err := p.AddGrant(spec, testNow)
	s.Require().NoError(err)
	_, err = p.AddGrant(spec, testNow)
	s.Require().ErrorIs(err, ErrDuplicateGrant)

	other := spec
	other.WorkspaceUID = testUID2
	_, err = p.AddGrant(other, testNow)
	s.Require().NoError(err, "same key may be granted to another workspace")
	s.Len(p.Workspaces, 2)
}

func (s *PolicySuite) TestAuthorizeMatrix() {
	p, g, d := enabledPolicy(s)
	s.Equal(g.ID, d.Grant.ID)
	s.Equal(1000, d.Grant.UID)

	wrongSigner, _ := newTestKey(s.T())
	_, err := p.Authorize(g.ID, wrongSigner.PublicKey())
	assertDenied(s, err, DenyKeyMismatch)

	_, err = p.Authorize(g.ID, nil)
	assertDenied(s, err, DenyKeyMismatch)

	_, err = p.Authorize("g-"+strings.Repeat("0", 32), wrongSigner.PublicKey())
	assertDenied(s, err, DenyUnknownGrant)

	for _, user := range []string{testRoot, "", testUser, "g-xyz", testTraversal, strings.ToUpper(g.ID)} {
		_, err = p.Authorize(user, wrongSigner.PublicKey())
		assertDenied(s, err, DenyBadUser)
	}

	p.SetEnabled(false)
	_, err = p.Authorize(g.ID, wrongSigner.PublicKey())
	assertDenied(s, err, DenyGatewayDisabled)
}

func (s *PolicySuite) TestEmptyPolicyNeverOpen() {
	p := mustPolicy(s.T())
	p.SetEnabled(true)
	signer, _ := newTestKey(s.T())
	_, err := p.Authorize("g-"+strings.Repeat("a", 32), signer.PublicKey())
	_, denied := errors.AsType[*DenyError](err)
	s.True(denied)
}

func (s *PolicySuite) TestWorkspaceDisableAndReenableRestoresOnlyValidGrants() {
	p, g, _ := enabledPolicy(s)
	spec2, signer2 := testSpec(s.T(), testUID1)
	g2, err := p.AddGrant(spec2, testNow)
	s.Require().NoError(err)

	_, err = p.RevokeGrant(g.ID)
	s.Require().NoError(err)
	p.SetWorkspaceEnabled(testContext, testUID1, false)
	_, err = p.Authorize(g2.ID, signer2.PublicKey())
	assertDenied(s, err, DenyWorkspaceDisabled)

	p.SetWorkspaceEnabled(testContext, testUID1, true)
	_, err = p.Authorize(g2.ID, signer2.PublicKey())
	s.Require().NoError(err)

	signer1Key := g.PublicKey
	parsed, err := ParsePublicKey(signer1Key)
	s.Require().NoError(err)
	_, err = p.Authorize(g.ID, parsed.Key)
	assertDenied(s, err, DenyGrantRevoked)
}

func (s *PolicySuite) TestRevokeIsPermanentAndNewGrantGetsNewID() {
	p, g, _ := enabledPolicy(s)
	revoked, err := p.RevokeGrant(g.ID)
	s.Require().NoError(err)
	s.True(revoked.Revoked)
	s.False(revoked.Enabled)

	_, err = p.RevokeGrant(g.ID)
	s.Require().NoError(err, "revoking twice is idempotent")
	_, err = p.RevokeGrant("g-" + strings.Repeat("1", 32))
	s.Require().ErrorIs(err, ErrGrantNotFound)

	parsed, err := ParsePublicKey(g.PublicKey)
	s.Require().NoError(err)
	spec := GrantSpec{
		Label: "again", Context: testContext, WorkspaceUID: testUID1,
		Identity: Identity{User: testUser, UID: 1000, GID: 1000}, PublicKey: g.PublicKey,
	}
	g2, err := p.AddGrant(spec, testNow)
	s.Require().NoError(err)
	s.NotEqual(g.ID, g2.ID)
	_, err = p.Authorize(g.ID, parsed.Key)
	assertDenied(s, err, DenyGrantRevoked)
	_, err = p.Authorize(g2.ID, parsed.Key)
	s.Require().NoError(err)
}

func (s *PolicySuite) TestRecheckDetectsChanges() {
	p, g, d := enabledPolicy(s)
	s.Require().NoError(p.Recheck(d))

	p.SetDisplayID(testContext, testUID1, "renamed")
	s.Require().NoError(p.Recheck(d), "a rename must keep the connection authorized")
	got, _ := p.FindGrant(g.ID)
	s.Equal("renamed", got.WorkspaceID)

	cloned := p.Clone()
	cloned.SetWorkspaceEnabled(testContext, testUID1, false)
	assertDenied(s, cloned.Recheck(d), DenyWorkspaceDisabled)
	cloned.SetWorkspaceEnabled(testContext, testUID1, true)
	assertDenied(s, cloned.Recheck(d), DenyStale)

	_, err := p.RevokeGrant(g.ID)
	s.Require().NoError(err)
	assertDenied(s, p.Recheck(d), DenyGrantRevoked)
}

func (s *PolicySuite) TestRevokeWorkspaceAndContext() {
	p := mustPolicy(s.T())
	for _, uid := range []string{"a", "b"} {
		spec, _ := testSpec(s.T(), uid)
		_, err := p.AddGrant(spec, testNow)
		s.Require().NoError(err)
	}
	other, _ := testSpec(s.T(), "c")
	other.Context = testOtherCtx
	_, err := p.AddGrant(other, testNow)
	s.Require().NoError(err)

	s.Equal(1, p.RevokeWorkspace(testContext, "a"))
	_, ok := p.FindWorkspace(testContext, "a")
	s.False(ok)
	s.Equal(1, p.RevokeContext(testContext))
	s.Equal(0, p.RevokeContext(testContext))
	_, ok = p.FindWorkspace(testOtherCtx, "c")
	s.True(ok)
	s.Equal(1, p.RevokeContext(testOtherCtx))
	s.Empty(p.Workspaces)
	s.Require().NoError(p.Validate())
}

const testWorkspaceIDA = "ws-a"

func (s *PolicySuite) TestCleanupUIDsListsLiveGrantsAndAccessRecordsInTheContext() {
	p := mustPolicy(s.T())
	named, _ := testSpec(s.T(), "a")
	named.WorkspaceID = testWorkspaceIDA
	again, _ := testSpec(s.T(), "a")
	again.WorkspaceID = "ws-stale"
	again.Label = "second"
	otherWS, _ := testSpec(s.T(), "b")
	otherWS.WorkspaceID = "ws-b"
	revoked, _ := testSpec(s.T(), "d")
	revoked.WorkspaceID = "ws-d"
	otherCtx, _ := testSpec(s.T(), "c")
	otherCtx.Context = testOtherCtx
	otherCtx.WorkspaceID = testWorkspaceIDA
	for _, spec := range []GrantSpec{named, again, otherWS, revoked, otherCtx} {
		_, err := p.AddGrant(spec, testNow)
		s.Require().NoError(err)
	}
	s.Equal(1, p.RevokeWorkspace(testContext, "d"))

	s.Equal(
		[]string{"a", "b"},
		p.CleanupUIDs(testContext),
		"names do not filter, revoked are skipped",
	)
	s.Equal([]string{"c"}, p.CleanupUIDs(testOtherCtx))
	s.Empty(p.CleanupUIDs("ctx-none"))

	// An access record outlives its revoked grants, so it is a candidate too.
	p.SetWorkspaceEnabled(testContext, "e", true)
	s.Equal([]string{"a", "b", "e"}, p.CleanupUIDs(testContext))
}

func (s *PolicySuite) TestGrantCapPrunesOnlyRevoked() {
	p := mustPolicy(s.T())
	for i := range MaxGrants {
		spec, _ := testSpec(s.T(), "uid-"+string(rune('a'+i%26))+strings.Repeat("x", i/26))
		_, err := p.AddGrant(spec, testNow.Add(testSecond(i)))
		s.Require().NoError(err)
	}
	extra, _ := testSpec(s.T(), "overflow")
	_, err := p.AddGrant(extra, testNow)
	s.Require().ErrorIs(err, ErrGrantLimit)
	s.Len(p.Grants, MaxGrants)

	_, err = p.RevokeGrant(p.Grants[0].ID)
	s.Require().NoError(err)
	_, err = p.AddGrant(extra, testNow)
	s.Require().NoError(err)
	s.Len(p.Grants, MaxGrants)
	s.Require().NoError(p.Validate())
}

func (s *PolicySuite) TestValidateRejects() {
	mutate := map[string]func(*Policy){
		"schema":      func(p *Policy) { p.SchemaVersion = 2 },
		"gateway id":  func(p *Policy) { p.Gateway.ID = "short" },
		"listen":      func(p *Policy) { p.Gateway.ListenAddress = testReserved },
		"generation":  func(p *Policy) { p.Gateway.Generation = 0 },
		"advertised":  func(p *Policy) { p.Gateway.AdvertisedHost = "::" },
		"workspace":   func(p *Policy) { p.Workspaces[0].Context = testTraversal },
		"grant id":    func(p *Policy) { p.Grants[0].ID = "g-1" },
		"fingerprint": func(p *Policy) { p.Grants[0].Fingerprint = "SHA256:bad" },
		testRoot:      func(p *Policy) { p.Grants[0].RunAsUser = testRoot },
		"uid":         func(p *Policy) { p.Grants[0].UID = 0 },
		"revoked on":  func(p *Policy) { p.Grants[0].Revoked = true },
		"duplicate":   func(p *Policy) { p.Grants = append(p.Grants, p.Grants[0]) },
	}
	for name, fn := range mutate {
		p := mustPolicy(s.T())
		spec, _ := testSpec(s.T(), testUID1)
		_, err := p.AddGrant(spec, testNow)
		s.Require().NoError(err)
		fn(p)
		s.Error(p.Validate(), name)
	}
}

func (s *PolicySuite) TestPublicKeyParsing() {
	_, good := newTestKey(s.T())
	parsed, err := ParsePublicKey(good + "\n# comment\n")
	s.Require().NoError(err)
	s.True(strings.HasPrefix(parsed.Fingerprint, "SHA256:"))

	_, err = ReadPublicKey(
		strings.NewReader(
			"-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n",
		),
	)
	s.Require().ErrorIs(err, ErrPrivateKey)

	_, err = ParsePublicKey(`command="/bin/true" ` + good)
	s.Require().Error(err)
	s.Contains(err.Error(), "options")

	_, err = ParsePublicKey("no-pty " + good)
	s.Require().Error(err)

	_, second := newTestKey(s.T())
	_, err = ParsePublicKey(good + second)
	s.Require().Error(err)

	_, err = ParsePublicKey("")
	s.Require().Error(err)

	_, err = ReadPublicKey(
		strings.NewReader(good + strings.Repeat("# pad\n", MaxPublicKeyFileBytes)),
	)
	s.Require().Error(err)
	s.Contains(err.Error(), "exceeds")
}

func (s *PolicySuite) TestKeyTypes() {
	weak, err := weakRSAKey()
	s.Require().NoError(err)
	pub, err := ssh.NewPublicKey(&weak.PublicKey)
	s.Require().NoError(err)
	_, err = ParsePublicKey(string(ssh.MarshalAuthorizedKey(pub)))
	s.Require().Error(err)
	s.Contains(err.Error(), "2048")

	strong, err := rsa.GenerateKey(rand.Reader, 2048)
	s.Require().NoError(err)
	pub, err = ssh.NewPublicKey(&strong.PublicKey)
	s.Require().NoError(err)
	_, err = ParsePublicKey(string(ssh.MarshalAuthorizedKey(pub)))
	s.Require().NoError(err)

	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	s.Require().NoError(err)
	pub, err = ssh.NewPublicKey(&ec.PublicKey)
	s.Require().NoError(err)
	_, err = ParsePublicKey(string(ssh.MarshalAuthorizedKey(pub)))
	s.Require().NoError(err)
}

func enabledPolicy(s *PolicySuite) (*Policy, Grant, Decision) {
	p := mustPolicy(s.T())
	spec, signer := testSpec(s.T(), testUID1)
	g, err := p.AddGrant(spec, testNow)
	s.Require().NoError(err)
	p.SetEnabled(true)
	p.SetWorkspaceEnabled(testContext, testUID1, true)
	d, err := p.Authorize(g.ID, signer.PublicKey())
	s.Require().NoError(err)

	return p, g, d
}

func assertDenied(s *PolicySuite, err error, reason DenyReason) {
	s.T().Helper()
	var d *DenyError
	s.Require().ErrorAs(err, &d)
	s.Equal(reason, d.Reason)
}

func (s *PolicySuite) TestRevokeMutationsPersistRemovalOfAccessRecordWithoutGrants() {
	spec, _ := testSpec(s.T(), testUID1)
	for _, m := range []Mutation{
		{Kind: MutRevokeWorkspace, Context: testContext, WorkspaceUID: testUID1},
		{Kind: MutRevokeContext, Context: testContext},
	} {
		// No grant at all: the access record is the only thing to remove.
		p := mustPolicy(s.T())
		p.SetWorkspaceEnabled(testContext, testUID1, true)
		gen := p.Gateway.Generation
		res, changed, err := m.Apply(p, testNow)
		s.Require().NoError(err, m.Kind)
		s.True(changed, "%s: removing the record is a change", m.Kind)
		s.Zero(res.Revoked, "%s: no grant was newly revoked", m.Kind)
		s.Greater(p.Gateway.Generation, gen)
		s.Empty(p.Workspaces)
		_, changed, err = m.Apply(p, testNow)
		s.Require().NoError(err)
		s.False(changed, "%s: repeating changes nothing", m.Kind)

		// The last grant was already revoked on its own.
		p = mustPolicy(s.T())
		g, err := p.AddGrant(spec, testNow)
		s.Require().NoError(err)
		p.SetWorkspaceEnabled(testContext, testUID1, true)
		_, err = p.RevokeGrant(g.ID)
		s.Require().NoError(err)
		s.Len(p.Workspaces, 1)
		res, changed, err = m.Apply(p, testNow)
		s.Require().NoError(err)
		s.True(changed, "%s: the record outlived its grant", m.Kind)
		s.Zero(res.Revoked)
		s.Empty(p.Workspaces)
	}
}

func TestRevokeWorkspaceWritesRemovalToDisk(t *testing.T) {
	e := newWorkerEnv(t)
	e.must(Mutation{Kind: MutRevokeGrant, GrantID: e.grant.ID})
	p, err := e.store.Load()
	require.NoError(t, err)
	require.Len(t, p.Workspaces, 1)

	out := e.must(Mutation{
		Kind: MutRevokeWorkspace, Context: testContext, WorkspaceUID: testUID1,
	})

	require.Zero(t, out.Result.Revoked)
	p, err = e.store.Load()
	require.NoError(t, err)
	require.Empty(t, p.Workspaces, "Store.Update must not drop the removal")
}
