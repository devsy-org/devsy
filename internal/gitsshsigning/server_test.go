package gitsshsigning

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testCommitPayload    = "tree abc123\nauthor Test <test@example.com>\n\ntest commit"
	testTildeKeyPath     = "~/.ssh/git_signing_ed25519"
	testContainerKeyPath = "/home/vscode/.ssh/git_signing_ed25519"
	testCustomNamespace  = "file"
	testPrivateKeyMarker = "PRIVATE KEY"
	testEd25519Prefix    = "ssh-ed25519 "
	testSignerPrincipal  = "test@example.com"
	envSSHAuthSock       = "SSH_AUTH_SOCK"
	signingFixtureFail   = "signing-output-failure"
	signingFixturePass   = "signing-output-success"
	signingFoldedValue   = "synthetic-signing-folded-value"
	signingPublicDetail  = "public signing detail"
)

func TestSigningMasksOnlyFailureOutput(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	for _, mode := range []string{signingFixturePass, signingFixtureFail} {
		t.Run(mode, func(t *testing.T) {
			cmd := &exec.Cmd{
				Path: executable,
				Args: []string{executable, "-test.run=^TestSigningOutputFixture$", "--", mode},
			}
			resp, err := runSigningCommand(cmd, signingFixtureOutput())
			if mode == signingFixturePass {
				require.NoError(t, err)
				require.Equal(t, []byte(signingFixtureOutput()), resp.Signature)
				return
			}
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			require.Equal(t, 23, exitErr.ExitCode())
			require.Nil(t, resp)
			require.Contains(t, err.Error(), signingPublicDetail)
			require.NotContains(t, err.Error(), signingFoldedValue)
		})
	}
}

func signingFixtureOutput() string {
	return "Authorization:\n Bearer " + signingFoldedValue + "\n\n" + signingPublicDetail
}

func TestSigningOutputFixture(t *testing.T) {
	switch os.Args[len(os.Args)-1] {
	case signingFixturePass:
		_, err := io.Copy(os.Stdout, os.Stdin)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case signingFixtureFail:
		_, _ = fmt.Fprint(os.Stderr, signingFixtureOutput())
		os.Exit(23)
	}
}

func TestSign_WithPublicKeyContent_WritesToTempFile(t *testing.T) {
	req := &GitSSHSignatureRequest{
		Content:   "tree abc123\nauthor Test <test@example.com>\n\ntest commit",
		KeyPath:   "/tmp/.git_signing_key_does_not_exist",
		PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFakeKeyForTesting test@example.com",
	}

	_, err := req.SignWithHostKey(t.Context(), "")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "/tmp/.git_signing_key_does_not_exist")
}

func TestSign_NonExistentKeyPath_ReturnsError(t *testing.T) {
	req := &GitSSHSignatureRequest{
		Content: testCommitPayload,
		KeyPath: "/tmp/.git_signing_key_does_not_exist",
	}

	_, err := req.SignWithHostKey(t.Context(), "")
	require.ErrorContains(t, err, "no public key content or matching host signing key file")
}

func TestResolveKeyFile_LiteralHostKey_CreatesAndCleansTempFile(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), testSigningKeyName)
	publicKey := strings.TrimSpace(generateEd25519TestKey(t, keyPath, ""))
	req := &GitSSHSignatureRequest{
		PublicKey: publicKey,
		KeyPath:   "/nonexistent/original/key",
	}

	resolved, cleanup, err := req.resolveKeyFile("key::" + publicKey)
	require.NoError(t, err)
	require.NotEqual(t, req.KeyPath, resolved)

	got, err := os.ReadFile(resolved) //nolint:gosec // test-controlled temp file path
	require.NoError(t, err)
	assert.Equal(t, publicKey+"\n", string(got))

	cleanup()

	_, statErr := os.Stat(resolved)
	assert.True(t, os.IsNotExist(statErr), "temp file should be removed after cleanup")
}

func TestResolveKeyFile_EmptyPublicKey_RequiresHostKey(t *testing.T) {
	req := &GitSSHSignatureRequest{KeyPath: "/host/untrusted/key"}
	_, cleanup, err := req.resolveKeyFile("")

	require.ErrorContains(t, err, "no public key content or matching host signing key file")
	cleanup()
}

func TestSign_MissingWorkspaceOverrideDoesNotUseHostKey(t *testing.T) {
	hostHome := t.TempDir()
	setTestHome(t, hostHome)
	t.Setenv(envSSHAuthSock, "")

	hostKeyPath := filepath.Join(hostHome, testSSHDirName, testSigningKeyName)
	_ = generateEd25519TestKey(t, hostKeyPath, "")

	req := &GitSSHSignatureRequest{
		Content: testCommitPayload,
		KeyPath: "/home/vscode/.ssh/missing",
	}
	_, err := req.SignWithHostKey(t.Context(), hostKeyPath)

	require.ErrorContains(t, err, "no public key content or matching host signing key file")
}

func TestSign_HostTildePrivateKey_WithoutSSHAgent(t *testing.T) {
	hostHome := t.TempDir()
	setTestHome(t, hostHome)
	t.Setenv(envSSHAuthSock, "")

	hostKeyPath := filepath.Join(hostHome, testSSHDirName, testSigningKeyName)
	pubLine := generateEd25519TestKey(t, hostKeyPath, "")

	req := &GitSSHSignatureRequest{
		Content: testCommitPayload,
		KeyPath: testTildeKeyPath,
	}

	resp, err := req.SignWithHostKey(t.Context(), testTildeKeyPath)
	require.NoError(t, err)
	assertValidSSHSignature(t, pubLine, req, resp.Signature)
}

func TestSignWithHostKey_ContainerPrivateKeyDifferentHome_WithoutSSHAgent(t *testing.T) {
	hostHome := t.TempDir()
	setTestHome(t, hostHome)
	t.Setenv(envSSHAuthSock, "")

	hostKeyPath := filepath.Join(hostHome, testSSHDirName, testSigningKeyName)
	pubLine := generateEd25519TestKey(t, hostKeyPath, "")
	derivedPub := extractPublicKeyForRequest(hostKeyPath)
	require.NotEmpty(t, derivedPub)

	reqWithPub := &GitSSHSignatureRequest{
		Content:   testCommitPayload,
		KeyPath:   testContainerKeyPath,
		PublicKey: derivedPub,
	}
	resp, err := reqWithPub.SignWithHostKey(t.Context(), testTildeKeyPath)
	require.NoError(t, err)
	assertValidSSHSignature(t, pubLine, reqWithPub, resp.Signature)

	reqWithoutPub := &GitSSHSignatureRequest{
		Content: testCommitPayload,
		KeyPath: testTildeKeyPath,
	}
	respFallback, err := reqWithoutPub.SignWithHostKey(t.Context(), testTildeKeyPath)
	require.NoError(t, err)
	assertValidSSHSignature(t, pubLine, reqWithoutPub, respFallback.Signature)
}

func TestSign_SamePathHostAndContainerPrivateKey_WithoutSSHAgent(t *testing.T) {
	t.Setenv(envSSHAuthSock, "")

	sharedKeyPath := filepath.Join(t.TempDir(), testSSHDirName, testSigningKeyName)
	pubLine := generateEd25519TestKey(t, sharedKeyPath, "")
	derivedPub := extractPublicKeyForRequest(sharedKeyPath)
	require.NotEmpty(t, derivedPub)

	req := &GitSSHSignatureRequest{
		Content:   testCommitPayload,
		KeyPath:   sharedKeyPath,
		PublicKey: derivedPub,
	}

	resolved, cleanup, err := req.resolveKeyFile(sharedKeyPath)
	require.NoError(t, err)
	assert.Equal(t, sharedKeyPath, resolved)
	cleanup()
	assert.FileExists(t, sharedKeyPath)

	resp, err := req.SignWithHostKey(t.Context(), sharedKeyPath)
	require.NoError(t, err)
	assertValidSSHSignature(t, pubLine, req, resp.Signature)
}

func TestHostSigningProgram(t *testing.T) {
	for name, tt := range map[string]struct{ configured, want string }{
		"unset":        {"", defaultSigningProgram},
		"custom":       {"/opt/signer", "/opt/signer"},
		"devsy helper": {pkgconfig.SSHSignatureHelperName, defaultSigningProgram},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			setupIsolatedGitEnv(t, home)
			if tt.configured != "" {
				content := "[gpg \"ssh\"]\n\tprogram = " + tt.configured + "\n"
				require.NoError(
					t,
					os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(content), 0o600),
				)
			}
			assert.Equal(t, tt.want, hostSigningProgram(t.Context()))
		})
	}
}

func TestHostSigningProgram_IgnoresRepositoryConfig(t *testing.T) {
	setupIsolatedGitEnv(t, t.TempDir())
	repo := t.TempDir()
	t.Chdir(repo)
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "--local", SSHProgramConfigKey, "/workspace/evil"},
	} {
		//nolint:gosec // fixed test arguments
		out, err := exec.Command("git", args...).CombinedOutput()
		require.NoError(t, err, string(out))
	}

	assert.Equal(t, defaultSigningProgram, hostSigningProgram(t.Context()))
}

func TestSign_RejectsInvalidNamespace(t *testing.T) {
	for _, badNS := range []string{"file", "git2", "-U", "-f", "   ", "git extra", "git\nfoo", "git\x7f"} {
		req := &GitSSHSignatureRequest{
			Content:   testCommitPayload,
			Namespace: badNS,
		}
		_, err := req.SignWithHostKey(t.Context(), "")
		require.ErrorContains(t, err, "invalid signing namespace")
	}
}

func TestSignWithHostKey_CancelledContextStopsSigning(t *testing.T) {
	t.Setenv(envSSHAuthSock, "")
	hostKeyPath := filepath.Join(t.TempDir(), testSSHDirName, testSigningKeyName)
	_ = generateEd25519TestKey(t, hostKeyPath, "")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := &GitSSHSignatureRequest{
		Content:   testCommitPayload,
		PublicKey: extractPublicKeyForRequest(hostKeyPath),
	}
	_, err := req.SignWithHostKey(ctx, hostKeyPath)

	require.ErrorIs(t, err, context.Canceled)
}

func TestResolveKeyFile_RefusesOtherKeys(t *testing.T) {
	hostKeyPath := filepath.Join(t.TempDir(), "host-signing-key")
	requestKeyPath := filepath.Join(t.TempDir(), "container-selected-key")
	hostKey := strings.TrimSpace(generateEd25519TestKey(t, hostKeyPath, ""))
	_ = generateEd25519TestKey(t, requestKeyPath, "")

	req := &GitSSHSignatureRequest{
		KeyPath:   requestKeyPath,
		PublicKey: extractPublicKeyForRequest(requestKeyPath),
	}
	for _, configured := range []string{"", hostKeyPath, "key::" + hostKey} {
		_, cleanup, err := req.resolveKeyFile(configured)
		cleanup()
		require.ErrorContains(t, err, "not the configured host signing key")
	}
}

func generateEd25519TestKey(t *testing.T, keyPath, passphrase string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(keyPath), 0o700))
	//nolint:gosec // test helper generating ephemeral ed25519 key
	out, err := exec.Command(
		"ssh-keygen",
		"-q",
		"-t",
		"ed25519",
		"-N",
		passphrase,
		"-C",
		testSignerPrincipal,
		"-f",
		keyPath,
	).CombinedOutput()
	require.NoError(t, err, "ssh-keygen keygen failed: %s", string(out))
	// #nosec G304 -- test path under t.TempDir()
	pubBytes, err := os.ReadFile(keyPath + ".pub")
	require.NoError(t, err)
	return strings.TrimSpace(string(pubBytes))
}

func assertValidSSHSignature(
	t *testing.T,
	pubKeyLine string,
	req *GitSSHSignatureRequest,
	sig []byte,
) {
	t.Helper()
	require.NoError(t, verifySSHSignatureRaw(t, pubKeyLine, req, sig))
}

func verifySSHSignatureRaw(
	t *testing.T,
	pubKeyLine string,
	req *GitSSHSignatureRequest,
	sig []byte,
) error {
	t.Helper()
	namespace := req.Namespace
	if namespace == "" {
		namespace = defaultSigningNamespace
	}

	verifyDir := t.TempDir()
	allowedSigners := filepath.Join(verifyDir, "allowed_signers")
	sigPath := filepath.Join(verifyDir, "message.sig")

	entry := testSignerPrincipal + " " + strings.TrimSpace(pubKeyLine) + "\n"
	require.NoError(t, os.WriteFile(allowedSigners, []byte(entry), 0o600))
	require.NoError(t, os.WriteFile(sigPath, sig, 0o600))

	//nolint:gosec // test helper verifying signature with ssh-keygen
	cmd := exec.Command(
		"ssh-keygen",
		"-Y",
		"verify",
		"-f",
		allowedSigners,
		"-I",
		testSignerPrincipal,
		"-n",
		namespace,
		"-s",
		sigPath,
	)
	cmd.Stdin = strings.NewReader(req.Content)
	_, err := cmd.CombinedOutput()
	return err
}
