package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const (
	fixedGatewayID = "00112233445566778899aabbccddeeff"
	fixedGrantID   = "g-0123456789abcdef0123456789abcdef"
	testContext    = "default"
	jsonFormat     = "json"
	plainFormat    = "plain"
	listenAddr     = "192.168.1.20:22022"
	advertiseHost  = "devbox.example.net"
)

type cliEnv struct {
	t     *testing.T
	store *gateway.Store
	ctl   *gateway.Controller
}

func newCLIEnv(t *testing.T) *cliEnv {
	t.Helper()
	home, err := os.MkdirTemp("", "gh")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv(config.EnvHome, home)
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	store, err := gateway.OpenDefault()
	require.NoError(t, err)

	return &cliEnv{t: t, store: store, ctl: &gateway.Controller{Store: store}}
}

// run executes `devsy gateway ARGS` and returns its stdout.
func (e *cliEnv) run(args ...string) (string, error) {
	root := &cobra.Command{Use: "devsy", SilenceUsage: true, SilenceErrors: true}
	gf := flags.DefineGlobalFlags(root.PersistentFlags())
	root.AddCommand(NewGatewayCmd(gf))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"gateway"}, args...))
	err := root.ExecuteContext(context.Background())

	return out.String(), err
}

func (e *cliEnv) mustRun(args ...string) string {
	e.t.Helper()
	out, err := e.run(args...)
	require.NoError(e.t, err, out)

	return out
}

// seedHostKey writes a fixed host key so fingerprints are stable.
func (e *cliEnv) seedHostKey() {
	seed := bytes.Repeat([]byte{7}, ed25519.SeedSize)
	block, err := ssh.MarshalPrivateKey(ed25519.NewKeyFromSeed(seed), "")
	require.NoError(e.t, err)
	path := filepath.Join(e.store.Dir(), "host_ed25519")
	require.NoError(e.t, os.WriteFile(path, pem.EncodeToMemory(block), 0o600))
}

// seedGrant adds one grant with a fixed ID and fixed gateway ID.
func (e *cliEnv) seedGrant() {
	e.t.Helper()
	pub, _, err := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{9}, 64)))
	require.NoError(e.t, err)
	sshPub, err := ssh.NewPublicKey(pub)
	require.NoError(e.t, err)
	spec := gateway.GrantSpec{
		Label:        "workstation",
		Context:      testContext,
		WorkspaceUID: "uid-1",
		WorkspaceID:  "horse-project",
		Identity:     gateway.Identity{User: "developer", UID: 1000, GID: 1000},
		PublicKey:    string(ssh.MarshalAuthorizedKey(sshPub)),
	}
	_, err = e.ctl.Mutate(
		context.Background(),
		gateway.Mutation{Kind: gateway.MutAddGrant, Grant: &spec},
	)
	require.NoError(e.t, err)
	_, err = e.store.Update(context.Background(), func(p *gateway.Policy) (bool, error) {
		p.Gateway.ID = fixedGatewayID
		p.Grants[0].ID = fixedGrantID
		p.Grants[0].CreatedAt = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

		return true, nil
	})
	require.NoError(e.t, err)
}

func (e *cliEnv) saveWorkspace(id, uid string) {
	e.t.Helper()
	require.NoError(e.t, provider.SaveWorkspaceConfig(
		&provider.Workspace{ID: id, UID: uid, Context: testContext}))
}

func TestConfigureOutputAndValidation(t *testing.T) {
	e := newCLIEnv(t)

	_, err := e.run("configure")
	require.ErrorContains(t, err, "--listen or --advertise-host")
	for _, bad := range []string{
		"127.0.0.1:2222", "127.0.0.1:80", "localhost:22022", "0.0.0.0", "10.0.0.1:99999",
	} {
		_, err := e.run("configure", "--listen", bad)
		require.Error(t, err, bad)
	}
	_, err = e.run("configure", "--advertise-host", "0.0.0.0")
	require.Error(t, err)

	out := e.mustRun("configure", "--listen", listenAddr, "--advertise-host", advertiseHost,
		"--result-format", jsonFormat)
	require.JSONEq(t, `{
  "gatewayId": "`+currentGatewayID(t, e)+`",
  "enabled": false,
  "listenAddress": "192.168.1.20:22022",
  "advertisedHost": "devbox.example.net",
  "remoteReachable": true,
  "generation": 2
}`, out)

	plain := e.mustRun(
		"configure",
		"--advertise-host",
		advertiseHost,
		"--result-format",
		plainFormat,
	)
	require.Equal(t, "Listen address: 192.168.1.20:22022\n"+
		"Advertised host: devbox.example.net\n"+
		"Reachable from: other machines that can reach this address\n", plain)
}

func currentGatewayID(t *testing.T, e *cliEnv) string {
	t.Helper()
	p, err := e.store.Load()
	require.NoError(t, err)

	return p.Gateway.ID
}

func TestLoopbackDefaultIsLocalOnly(t *testing.T) {
	e := newCLIEnv(t)
	out := e.mustRun("configure", "--advertise-host", advertiseHost, "--result-format", plainFormat)
	require.Contains(t, out, "Reachable from: this machine only")
}

func TestListGolden(t *testing.T) {
	e := newCLIEnv(t)
	e.seedGrant()

	require.Equal(t, `{
  "gateway": {
    "gatewayId": "`+fixedGatewayID+`",
    "enabled": false,
    "listenAddress": "127.0.0.1:22022",
    "advertisedHost": "",
    "remoteReachable": false,
    "generation": 3
  },
  "grants": [
    {
      "id": "`+fixedGrantID+`",
      "label": "workstation",
      "context": "default",
      "workspaceId": "horse-project",
      "workspaceUid": "uid-1",
      "user": "developer",
      "uid": 1000,
      "gid": 1000,
      "fingerprint": "`+grantFingerprint(t, e)+`",
      "state": "workspace-disabled",
      "createdAt": "2026-12-01T10:00:00Z"
    }
  ],
  "workspaces": [
    {
      "context": "default",
      "workspaceUid": "uid-1",
      "enabled": false
    }
  ]
}
`, e.mustRun("list", "--result-format", jsonFormat))

	plain := stripANSI(e.mustRun("list", "--result-format", plainFormat))
	fp := grantFingerprint(t, e)
	require.Equal(
		t,
		"┌"+bar(34)+"┬"+bar(11)+"┬"+bar(21)+"┬"+bar(9)+"┬"+bar(len(fp))+"┬"+bar(18)+"┐\n"+
			"│ID                                │Label      │Workspace            │User     │"+
			pad("Fingerprint", len(fp))+"│State             │\n"+
			"├"+bar(34)+"┼"+bar(11)+"┼"+bar(21)+"┼"+bar(9)+"┼"+bar(len(fp))+"┼"+bar(18)+"┤\n"+
			"│"+fixedGrantID+"│workstation│default/horse-project│developer│"+fp+"│workspace-disabled│\n"+
			"└"+bar(34)+"┴"+bar(11)+"┴"+bar(21)+"┴"+bar(9)+"┴"+bar(len(fp))+"┴"+bar(18)+"┘\n",
		plain,
	)
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripANSI(s string) string { return ansi.ReplaceAllString(s, "") }

func bar(n int) string { return strings.Repeat("─", n) }

func pad(s string, n int) string { return s + strings.Repeat(" ", n-len(s)) }

func grantFingerprint(t *testing.T, e *cliEnv) string {
	t.Helper()
	p, err := e.store.Load()
	require.NoError(t, err)

	return p.Grants[0].Fingerprint
}

func TestListEmptyLeavesNothingOnDisk(t *testing.T) {
	home, err := os.MkdirTemp("", "gh")
	require.NoError(t, err)
	defer func() { _ = os.RemoveAll(home) }()
	t.Setenv(config.EnvHome, home)
	config.ResetPathManager()
	defer config.ResetPathManager()
	e := &cliEnv{t: t}

	out := e.mustRun("list", "--result-format", plainFormat)
	require.Contains(t, out, "No grants")
	status := e.mustRun("status", "--result-format", plainFormat)
	require.Contains(t, status, "not configured")
	require.NoDirExists(t, filepath.Join(home, "gateway"), "read-only commands create nothing")
}

func TestConfigSnippetGolden(t *testing.T) {
	e := newCLIEnv(t)
	e.seedHostKey()
	e.seedGrant()
	e.mustRun("configure", "--listen", listenAddr, "--advertise-host", advertiseHost)

	out := e.mustRun("config", fixedGrantID, "--result-format", plainFormat)
	info, err := e.store.HostKeyInfo()
	require.NoError(t, err)
	clientFP := grantFingerprint(t, e)
	require.Equal(t, `# Add to ~/.ssh/config on the client machine.
# Replace YOUR_PRIVATE_KEY with the private key for `+clientFP+`.
# Connecting starts the workspace's existing container if it is stopped.
Host horse-project-`+fixedGrantID+`
  HostName devbox.example.net
  Port 22022
  User `+fixedGrantID+`
  IdentityFile ~/.ssh/YOUR_PRIVATE_KEY
  IdentitiesOnly yes
  HostKeyAlias devsy-gateway-`+currentGatewayID(t, e)+`
  UserKnownHostsFile ~/.ssh/devsy-gateway-known-hosts
  StrictHostKeyChecking yes
  ForwardAgent no

# Add to ~/.ssh/devsy-gateway-known-hosts on the client machine:
devsy-gateway-`+currentGatewayID(t, e)+` `+info.Line+`

# Host key fingerprint: `+info.Fingerprint+`
`, out)
	require.NotContains(t, out, "PRIVATE KEY-----")
	require.NotContains(t, out, e.store.Dir(), "no host-local path may reach the client")

	jsonOut := e.mustRun("config", fixedGrantID, "--result-format", jsonFormat)
	require.Contains(t, jsonOut, `"hostKeyFingerprint": "`+info.Fingerprint+`"`)
	require.Contains(t, jsonOut, `"user": "`+fixedGrantID+`"`)
}

func TestConfigRefusesUnsafeStates(t *testing.T) {
	e := newCLIEnv(t)
	e.seedGrant()

	_, err := e.run("config", "g-"+strings.Repeat("f", 32))
	require.ErrorContains(t, err, "not found")

	e.mustRun("configure", "--listen", "0.0.0.0:22022")
	_, err = e.run("config", fixedGrantID)
	require.ErrorContains(t, err, "--advertise-host", "a wildcard bind needs an advertised host")

	e.mustRun("configure", "--listen", "127.0.0.1:22022", "--advertise-host", advertiseHost)
	e.mustRun("revoke", fixedGrantID)
	_, err = e.run("config", fixedGrantID)
	require.ErrorContains(t, err, "revoked")
}

func TestEnableDisableAndRevokeOffline(t *testing.T) {
	e := newCLIEnv(t)
	e.saveWorkspace("horse-project", "uid-1")
	e.seedGrant()

	out := e.mustRun("enable", "horse-project", "--result-format", jsonFormat)
	var res AccessResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	require.Equal(t, AccessResult{
		Context: testContext, WorkspaceID: "horse-project", WorkspaceUID: "uid-1", Enabled: true,
		AppliedBy: "policy-file", AppliedGen: 0, PolicyGeneration: res.PolicyGeneration,
	}, res)
	require.NotZero(t, res.PolicyGeneration)
	plain := e.mustRun("enable", "horse-project", "--result-format", plainFormat)
	require.Contains(t, plain, "Remote access enabled for default/horse-project.")
	require.Contains(t, plain, "The gateway is not running; the change applies on start.")
	p, err := e.store.Load()
	require.NoError(t, err)
	w, ok := p.FindWorkspace(testContext, "uid-1")
	require.True(t, ok)
	require.True(t, w.Enabled)

	e.mustRun("disable", "horse-project")
	p, err = e.store.Load()
	require.NoError(t, err)
	w, _ = p.FindWorkspace(testContext, "uid-1")
	require.False(t, w.Enabled)

	revoked := e.mustRun("revoke", fixedGrantID, "--result-format", plainFormat)
	require.Equal(
		t,
		"Revoked "+fixedGrantID+". The gateway is not running, so no sessions were open.\n",
		revoked,
	)
	p, err = e.store.Load()
	require.NoError(t, err)
	g, _ := p.FindGrant(fixedGrantID)
	require.True(t, g.Revoked)
}

func TestEnableDisableExpectedUID(t *testing.T) {
	e := newCLIEnv(t)
	e.saveWorkspace("horse-project", "uid-1")
	e.seedGrant()
	gen := func() uint64 {
		p, err := e.store.Load()
		require.NoError(t, err)

		return p.Gateway.Generation
	}
	before := gen()

	for _, verb := range []string{"enable", "disable"} {
		_, err := e.run(verb, "horse-project", "--expected-uid", "uid-other")
		require.ErrorContains(t, err, "was recreated since it was loaded", verb)
	}
	require.Equal(t, before, gen(), "a mismatch changes no policy")

	out := e.mustRun("enable", "horse-project", "--expected-uid", "uid-1",
		"--result-format", jsonFormat)
	var res AccessResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	require.True(t, res.Enabled)
	require.Equal(t, "uid-1", res.WorkspaceUID)
	p, err := e.store.Load()
	require.NoError(t, err)
	w, ok := p.FindWorkspace(testContext, "uid-1")
	require.True(t, ok)
	require.True(t, w.Enabled)

	e.mustRun("disable", "horse-project", "--expected-uid", "uid-1")
	p, err = e.store.Load()
	require.NoError(t, err)
	w, _ = p.FindWorkspace(testContext, "uid-1")
	require.False(t, w.Enabled)
}

func TestGrantExpectedUIDMismatchFailsBeforeIdentityCheck(t *testing.T) {
	e := newCLIEnv(t)
	e.saveWorkspace("horse-project", "uid-1")
	_, priv, err := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{3}, 64)))
	require.NoError(t, err)
	sshPub, err := ssh.NewPublicKey(priv.Public())
	require.NoError(t, err)
	pubFile := filepath.Join(t.TempDir(), "id.pub")
	require.NoError(t, os.WriteFile(pubFile, ssh.MarshalAuthorizedKey(sshPub), 0o600))
	args := []string{"grant", "horse-project", "--name", "w", "--public-key-file", pubFile}

	// No --user and no configured user: a run that reaches identity
	// verification fails with "pass --user", so only an earlier check can
	// produce the mismatch error.
	_, err = e.run(append(args, "--expected-uid", "uid-other")...)
	require.ErrorContains(t, err, "was recreated since it was loaded")
	_, err = e.store.Load()
	require.ErrorIs(t, err, gateway.ErrNoPolicy, "a refused grant writes no policy")

	_, err = e.run(append(args, "--expected-uid", "uid-1")...)
	require.ErrorContains(t, err, "pass --user", "a matching UID proceeds as before")
}

func TestEnableRejectsUnknownAndPlatformWorkspaces(t *testing.T) {
	e := newCLIEnv(t)
	_, err := e.run("enable", "missing")
	require.ErrorContains(t, err, "not found")

	require.NoError(t, provider.SaveWorkspaceConfig(&provider.Workspace{
		ID: "managed", UID: "uid-pro", Context: testContext, Platform: &provider.PlatformMetadata{},
	}))
	_, err = e.run("enable", "managed")
	require.ErrorContains(t, err, "platform")

	require.NoError(t, provider.SaveWorkspaceConfig(
		&provider.Workspace{ID: "legacy", Context: testContext}))
	_, err = e.run("enable", "legacy")
	require.ErrorContains(t, err, "no uid")
}

func TestGrantRejectsBadInputBeforeAnyProviderWork(t *testing.T) {
	e := newCLIEnv(t)
	e.saveWorkspace("horse-project", "uid-1")
	dir := t.TempDir()
	private := filepath.Join(dir, "id_ed25519")
	_, priv, err := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{3}, 64)))
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKey(priv, "")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(private, pem.EncodeToMemory(block), 0o600))
	optioned := filepath.Join(dir, "optioned.pub")
	sshPub, err := ssh.NewPublicKey(priv.Public())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(optioned,
		append([]byte(`command="/bin/true" `), ssh.MarshalAuthorizedKey(sshPub)...), 0o600))

	_, err = e.run("grant", "horse-project", "--public-key-file", private)
	require.ErrorContains(t, err, "--name")
	_, err = e.run("grant", "horse-project", "--name", "w", "--public-key-file", private)
	require.ErrorContains(t, err, "private key")
	_, err = e.run("grant", "horse-project", "--name", "w", "--public-key-file", optioned)
	require.ErrorContains(t, err, "options")
	_, err = e.run("grant", "horse-project", "--name", "w",
		"--public-key-file", filepath.Join(dir, "missing.pub"))
	require.Error(t, err)

	pubFile := filepath.Join(dir, "id.pub")
	require.NoError(t, os.WriteFile(pubFile, ssh.MarshalAuthorizedKey(sshPub), 0o600))
	_, err = e.run("grant", "no-such-workspace", "--name", "w", "--public-key-file", pubFile)
	require.ErrorContains(t, err, "not found")
	_, err = e.run("grant", "horse-project", "--name", "w", "--public-key-file", pubFile)
	require.ErrorContains(
		t,
		err,
		"pass --user",
		"no configured user means an explicit one is required",
	)

	_, err = e.run(
		"grant",
		"horse-project",
		"--name",
		"w",
		"--public-key-file",
		pubFile,
		"--user",
		"root",
	)
	require.ErrorContains(t, err, "root")
	_, err = e.store.Load()
	require.ErrorIs(t, err, gateway.ErrNoPolicy, "a failed grant writes no policy")
}

func TestStatusReportsHostKeyFingerprintWithoutCreatingOne(t *testing.T) {
	e := newCLIEnv(t)
	e.mustRun("configure", "--advertise-host", advertiseHost)

	out := e.mustRun("status", "--result-format", jsonFormat)
	require.NotContains(t, out, "hostKeyFingerprint")
	_, err := os.Stat(filepath.Join(e.store.Dir(), "host_ed25519"))
	require.ErrorIs(t, err, os.ErrNotExist, "status must not create a host key")

	e.seedHostKey()
	info, err := e.store.HostKeyInfo()
	require.NoError(t, err)
	out = e.mustRun("status", "--result-format", jsonFormat)
	require.Contains(t, out, `"hostKeyFingerprint": "`+info.Fingerprint+`"`)
}

func TestStatusAndSessionsWithoutWorker(t *testing.T) {
	e := newCLIEnv(t)
	e.mustRun("configure", "--advertise-host", advertiseHost)

	out := e.mustRun("status", "--result-format", jsonFormat)
	require.JSONEq(t, `{
  "configured": true,
  "gateway": {
    "gatewayId": "`+currentGatewayID(t, e)+`",
    "enabled": false,
    "listenAddress": "127.0.0.1:22022",
    "advertisedHost": "devbox.example.net",
    "remoteReachable": false,
    "generation": 2
  },
  "worker": {"state": "stopped", "appliedGeneration": 0}
}`, out)
	plain := e.mustRun("status", "--result-format", plainFormat)
	require.Equal(t, "Saved listen address: 127.0.0.1:22022\n"+
		"Saved choice: enabled=false\n"+
		"Worker: stopped\n", plain)

	_, err := e.run("sessions")
	require.ErrorContains(t, err, "not running")
	_, err = e.run("disconnect", "c-1234")
	require.ErrorContains(t, err, "not running")
}

func TestStopWithoutWorkerKeepsGrantsAndIsRepeatable(t *testing.T) {
	e := newCLIEnv(t)
	e.seedGrant()
	for range 2 {
		out := e.mustRun("stop", "--result-format", jsonFormat)
		require.JSONEq(t, `{"stopped": true}`, out)
	}
	p, err := e.store.Load()
	require.NoError(t, err)
	require.False(t, p.Gateway.Enabled)
	require.Len(t, p.Grants, 1)
}

func TestCommandSetAndGlobalFlags(t *testing.T) {
	root := &cobra.Command{Use: "devsy"}
	gf := flags.DefineGlobalFlags(root.PersistentFlags())
	gw := NewGatewayCmd(gf)
	root.AddCommand(gw)

	var got []string
	for _, c := range gw.Commands() {
		got = append(got, c.Name())
	}
	require.ElementsMatch(t, []string{
		"configure", "grant", "list", "config", "enable", "disable", "start", "serve",
		"status", "sessions", "disconnect", "revoke", "stop",
	}, got)
	for _, name := range []string{"home", "context", "result-format"} {
		require.NotNil(t, gw.InheritedFlags().Lookup(name), name)
	}
}

func TestSlug(t *testing.T) {
	require.Equal(t, "horse-project", slug("Horse Project!"))
	require.Equal(t, "a-b", slug("--a__b--"))
	require.Empty(t, slug("!!!"))
}

func TestHostAliasIsUniquePerGrant(t *testing.T) {
	dev := gateway.Grant{ID: "g-" + strings.Repeat("a", 32), Context: "dev", WorkspaceID: "project"}
	staging := gateway.Grant{
		ID: "g-" + strings.Repeat("b", 32), Context: "staging", WorkspaceID: "project",
	}
	cfg := ClientConfig{
		Host:         advertiseHost,
		Port:         "22022",
		User:         "x",
		HostKeyAlias: "devsy-gateway-1",
	}

	a, b := sshConfigBlock(dev, cfg), sshConfigBlock(staging, cfg)

	require.Contains(t, a, "Host project-"+dev.ID+"\n")
	require.Contains(t, b, "Host project-"+staging.ID+"\n")
	require.NotEqual(t, hostAlias(dev), hostAlias(staging))
	require.Contains(
		t,
		a,
		"HostKeyAlias devsy-gateway-1",
		"the shared gateway host key alias stays",
	)
	require.Equal(t, dev.ID, hostAlias(gateway.Grant{ID: dev.ID}), "no name falls back to the ID")
}

func TestNextStepsActiveGrantNeedsStartOnlyWithoutWorker(t *testing.T) {
	active := GrantView{ID: fixedGrantID, Context: testContext, WorkspaceID: "ws", State: "active"}

	require.Equal(t, "Next: devsy gateway start, devsy gateway config "+fixedGrantID,
		nextSteps(active, false))
	require.Equal(t, "Next: devsy gateway config "+fixedGrantID, nextSteps(active, true))
}

// The policy says active, but nothing runs: enabled and not started.
func TestRenderGrantShowsStartForActiveGrantWithoutWorker(t *testing.T) {
	e := newCLIEnv(t)
	e.saveWorkspace("horse-project", "uid-1")
	e.seedGrant()
	e.mustRun("enable", "horse-project")
	_, err := e.ctl.Mutate(context.Background(), gateway.Mutation{
		Kind: gateway.MutSetEnabled, Enabled: true,
	})
	require.NoError(t, err)
	p, err := e.store.Load()
	require.NoError(t, err)
	g, ok := p.FindGrant(fixedGrantID)
	require.True(t, ok)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(context.Background())
	c := &grantCmd{base: base{&flags.GlobalFlags{ResultFormat: plainFormat}}}
	require.NoError(t, c.renderGrant(cmd, e.ctl, g))

	require.Contains(t, out.String(), "State: active")
	require.Contains(t, out.String(), "devsy gateway start")
}
