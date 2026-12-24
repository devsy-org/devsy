package inworkspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/ssh"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cryptossh "golang.org/x/crypto/ssh"
)

func encodeTestToken(t *testing.T, tok token.Token) string {
	t.Helper()
	raw, err := json.Marshal(&tok)
	if err != nil {
		t.Fatalf("marshal token: %v", err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

const testEd25519PubKey = "ssh-ed25519 " +
	"AAAAC3NzaC1lZDI1NTE5AAAAIDuxlhheJj+ON3HxiToVhg+Tj1+/cqLgkBQ8KkKr2T87 " +
	"test@example"

func TestSSHServerTCPListen(t *testing.T) {
	const listenFlag = "--tcp-listen"
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, listener.Close()) })
	address := listener.Addr().String()
	withKey := encodeTestToken(t, token.Token{
		AuthorizedKeys: base64.StdEncoding.EncodeToString([]byte(testEd25519PubKey + "\n")),
	})

	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "uses selected address",
			args: []string{listenFlag, address, "--token", withKey},
			want: "address " + address + " already in use",
		},
		{
			name: "requires keys",
			args: []string{listenFlag, address, "--token", encodeTestToken(t, token.Token{})},
			want: listenFlag + " requires at least one authorized key in --token",
		},
		{
			name: "requires address",
			args: []string{listenFlag + "="},
			want: listenFlag + " requires an address",
		},
		{
			name: "conflicts with stdio",
			args: []string{listenFlag, address, "--stdio"},
			want: "none of the others can be",
		},
		{
			name: "conflicts with address",
			args: []string{listenFlag, address, "--address", address},
			want: "none of the others can be",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cmd := NewSSHServerCmd(&flags.GlobalFlags{})
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			cmd.SetArgs(tt.args)
			require.ErrorContains(t, cmd.ExecuteContext(t.Context()), tt.want)
		})
	}
}

func TestSSHServerTCPListenAuthorizedKeys(t *testing.T) {
	newSigner := func() cryptossh.Signer {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		signer, err := cryptossh.NewSignerFromKey(private)
		require.NoError(t, err)
		return signer
	}
	accepted, rejected := newSigner(), newSigner()

	probe, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := probe.Addr().String()
	require.NoError(t, probe.Close())

	ctx, cancel := context.WithCancel(t.Context())
	cmd := NewSSHServerCmd(&flags.GlobalFlags{})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{"--tcp-listen", address, "--token", encodeTestToken(t, token.Token{
		AuthorizedKeys: base64.StdEncoding.EncodeToString(
			cryptossh.MarshalAuthorizedKey(accepted.PublicKey())),
	})})
	served := make(chan error, 1)
	go func() { served <- cmd.ExecuteContext(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-served:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			assert.Fail(t, "ssh server did not stop")
		}
	})

	dial := func(signer cryptossh.Signer) (*cryptossh.Client, error) {
		return cryptossh.Dial("tcp", address, &cryptossh.ClientConfig{
			User:            config.BinaryName,
			Auth:            []cryptossh.AuthMethod{cryptossh.PublicKeys(signer)},
			HostKeyCallback: cryptossh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
			Timeout:         5 * time.Second,
		})
	}
	var client *cryptossh.Client
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		client, err = dial(accepted)
		assert.NoError(c, err)
	}, 10*time.Second, 50*time.Millisecond)
	require.NoError(t, client.Close())

	_, err = dial(rejected)
	require.ErrorContains(t, err, "unable to authenticate")
}

func TestParseSSHTokenEmpty(t *testing.T) {
	keys, hostKey, err := parseSSHToken("")
	if err != nil || keys != nil || hostKey != nil {
		t.Fatalf("expected zeroes, got keys=%v hostKey=%v err=%v", keys, hostKey, err)
	}
}

func TestParseSSHTokenInvalid(t *testing.T) {
	_, _, err := parseSSHToken("not-a-valid-token-blob")
	if err == nil || !strings.Contains(err.Error(), "parse token") {
		t.Fatalf("want parse error, got %v", err)
	}
}

func TestParseSSHTokenWithKeys(t *testing.T) {
	encoded := encodeTestToken(t, token.Token{
		AuthorizedKeys: base64.StdEncoding.EncodeToString([]byte(testEd25519PubKey + "\n")),
		HostKey:        base64.StdEncoding.EncodeToString([]byte("hostkeybytes")),
	})
	keys, hostKey, err := parseSSHToken(encoded)
	if err != nil {
		t.Fatalf("parseSSHToken: %v", err)
	}
	if len(keys) != 1 {
		t.Errorf("want 1 key, got %d", len(keys))
	}
	if string(hostKey) != "hostkeybytes" {
		t.Errorf("hostKey = %q", hostKey)
	}
}

func TestDecodeAuthorizedKeysMultiple(t *testing.T) {
	blob := testEd25519PubKey + "\n" + testEd25519PubKey + "\n"
	keys, err := decodeAuthorizedKeys(base64.StdEncoding.EncodeToString([]byte(blob)))
	if err != nil {
		t.Fatalf("decodeAuthorizedKeys: %v", err)
	}
	if len(keys) != 2 {
		t.Errorf("want 2 keys, got %d", len(keys))
	}
}

func TestDecodeAuthorizedKeysBadBase64(t *testing.T) {
	_, err := decodeAuthorizedKeys("!!!not-base64!!!")
	if err == nil || !strings.Contains(err.Error(), "decode authorized keys") {
		t.Fatalf("want wrapped decode error, got %v", err)
	}
}

func TestDecodeBase64BytesEmpty(t *testing.T) {
	out, err := decodeBase64Bytes("", "host key")
	if err != nil || out != nil {
		t.Fatalf("want (nil,nil), got (%v,%v)", out, err)
	}
}

func TestDecodeBase64BytesError(t *testing.T) {
	_, err := decodeBase64Bytes("!!!", "host key")
	if err == nil || !strings.Contains(err.Error(), "decode host key") {
		t.Fatalf("want wrapped error with label, got %v", err)
	}
}

func TestEnsureActivityFileCreatesAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "activity")
	if err := ensureActivityFile(path); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected file to exist: %v", err)
	}
	// idempotent
	if err := ensureActivityFile(path); err != nil {
		t.Fatalf("second call: %v", err)
	}
}

func TestEnsureActivityFileSurfacesNonExistErrors(t *testing.T) {
	// Path through a non-directory is ENOTDIR, which is neither nil nor ErrNotExist -
	// must surface as-is instead of falling into the create branch.
	tmp := t.TempDir()
	regular := filepath.Join(tmp, "regular")
	if err := os.WriteFile(regular, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(regular, "child")
	err := ensureActivityFile(bad)
	if err == nil {
		t.Fatal("expected error for path under a regular file")
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Errorf("want non-ErrNotExist error surfaced, got %v", err)
	}
}

type fakeServer struct {
	shutdownCalls int
	shutdownErr   error
}

func (*fakeServer) Serve(net.Listener) error { return nil }
func (*fakeServer) ListenAndServe() error    { return nil }
func (f *fakeServer) Shutdown(context.Context) error {
	f.shutdownCalls++
	return f.shutdownErr
}

func TestShutdownOnCancelInvokesServer(t *testing.T) {
	f := &fakeServer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		shutdownOnCancel(ctx, f)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdownOnCancel did not return after ctx cancel")
	}
	if f.shutdownCalls != 1 {
		t.Errorf("Shutdown calls = %d, want 1", f.shutdownCalls)
	}
}

func TestIgnoreServerClosed(t *testing.T) {
	if err := ignoreServerClosed(nil); err != nil {
		t.Errorf("nil should map to nil, got %v", err)
	}
	if err := ignoreServerClosed(ssh.ErrServerClosed); err != nil {
		t.Errorf("ErrServerClosed should map to nil, got %v", err)
	}
	if err := ignoreServerClosed(net.ErrClosed); err != nil {
		t.Errorf("net.ErrClosed should map to nil, got %v", err)
	}
	other := errors.New("boom")
	if err := ignoreServerClosed(other); err != other {
		t.Errorf("unrelated error should pass through, got %v", err)
	}
}

func TestEnsureActivityFile_CreatesWorldWritableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devsy.activity")

	require.NoError(t, ensureActivityFile(path))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o666), info.Mode().Perm(),
		"the activity file must be 0666 so both the root browser-IDE tunnel and "+
			"a non-root GPG-forwarding tunnel can touch it")
}

func TestEnsureActivityFile_NoOpsWhenFileAlreadyExists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devsy.activity")
	require.NoError(t, os.WriteFile(path, []byte("existing"), 0o600))

	require.NoError(t, ensureActivityFile(path))

	data, err := os.ReadFile(path) //nolint:gosec // test-owned temp path
	require.NoError(t, err)
	assert.Equal(t, "existing", string(data),
		"ensureActivityFile must not truncate a file that already exists")

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o666), info.Mode().Perm(),
		"a stale restrictive mode left by an existing file must still get widened")
}

func TestTouchActivityFile_CreatesFileAndUpdatesMtime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devsy.activity")

	touchActivityFile(path)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o666), info.Mode().Perm())
	assert.WithinDuration(t, time.Now(), info.ModTime(), 2*time.Second)
}

func TestTouchActivityFile_UpdatesMtimeOfExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devsy.activity")
	old := time.Now().Add(-time.Hour)
	//nolint:gosec // test fixture, intentional
	require.NoError(t, os.WriteFile(path, nil, 0o666))
	require.NoError(t, os.Chtimes(path, old, old))

	touchActivityFile(path)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), info.ModTime(), 2*time.Second,
		"touchActivityFile must advance mtime on an already-existing file")
}
