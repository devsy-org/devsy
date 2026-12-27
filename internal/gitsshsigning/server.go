package gitsshsigning

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/internal/git"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"golang.org/x/crypto/ssh"
)

const (
	defaultSigningNamespace = "git"
	defaultSigningProgram   = "ssh-keygen"
)

// GitSSHSignatureRequest describes an SSH signature request forwarded from a workspace container.
type GitSSHSignatureRequest struct {
	Content   string
	KeyPath   string
	PublicKey string // Public key content; when set, written to a temp file for ssh-keygen.
	Namespace string `json:",omitempty"`
}

// GitSSHSignatureResponse holds the raw SSH signature produced by ssh-keygen.
type GitSSHSignatureResponse struct {
	Signature []byte
}

// SignWithHostKey signs the content, preferring a matching host signing key file when available.
func (req *GitSSHSignatureRequest) SignWithHostKey(
	ctx context.Context,
	hostSigningKey string,
) (*GitSSHSignatureResponse, error) {
	namespace, err := resolveSigningNamespace(req.Namespace)
	if err != nil {
		return nil, err
	}

	keyFile, cleanup, err := req.resolveKeyFile(hostSigningKey)
	if err != nil {
		return nil, fmt.Errorf("resolve signing key: %w", err)
	}
	defer cleanup()
	//nolint:gosec // program is the user's own git config, keyFile is a temp path or validated signing key path
	cmd := exec.CommandContext(
		ctx,
		hostSigningProgram(ctx),
		"-Y",
		"sign",
		"-f",
		keyFile,
		"-n",
		namespace,
	)
	return runSigningCommand(cmd, req.Content)
}

// hostSigningProgram returns the host's gpg.ssh.program, or ssh-keygen when it isn't set.
// It only reads the global config, because a workspace can write to the config of a mounted repository.
func hostSigningProgram(ctx context.Context) string {
	program, err := git.At("").Config().Get(ctx, SSHProgramConfigKey, git.ScopeGlobal)
	if err != nil {
		log.Debugf("failed to read %s: %v", SSHProgramConfigKey, err)
	}
	// Devsy's own helper is set when the host is itself a workspace, and it can't sign from stdin.
	if err != nil || program == "" || program == pkgconfig.SSHSignatureHelperName {
		return defaultSigningProgram
	}
	return program
}

func runSigningCommand(cmd *exec.Cmd, content string) (*GitSSHSignatureResponse, error) {
	cmd.Stdin = strings.NewReader(content)
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf(
			"failed to sign commit: %w, stderr: %s",
			err,
			diagnosticredact.EnvironmentRecord(stderr.String()),
		)
	}

	return &GitSSHSignatureResponse{
		Signature: out.Bytes(),
	}, nil
}

// resolveKeyFile returns the path to use for ssh-keygen -f and a cleanup function.
func (req *GitSSHSignatureRequest) resolveKeyFile(hostSigningKey string) (string, func(), error) {
	noop := func() {}
	hostKeyPath := ExpandSigningKeyPath(hostSigningKey)

	if req.PublicKey == "" {
		if hostKeyPath != "" &&
			(req.KeyPath == hostSigningKey || req.KeyPath == hostKeyPath) &&
			regularFileExists(hostKeyPath) {
			return hostKeyPath, noop, nil
		}
		return "", noop, errors.New("no public key content or matching host signing key file")
	}

	if !matchesHostSigningKey(hostKeyPath, req.PublicKey) {
		return "", noop, errors.New("public key is not the configured host signing key")
	}
	if !IsLiteralSSHKey(hostKeyPath) {
		return hostKeyPath, noop, nil
	}

	return writeTempPublicKeyFile(req.PublicKey)
}

func matchesHostSigningKey(hostKey, publicKey string) bool {
	if !IsLiteralSSHKey(hostKey) {
		return hostFileMatchesPublicKey(hostKey, publicKey)
	}
	configured, _, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.TrimPrefix(hostKey, "key::")))
	if err != nil {
		return false
	}
	requested, _, _, _, err := ssh.ParseAuthorizedKey([]byte(publicKey))
	return err == nil && bytes.Equal(configured.Marshal(), requested.Marshal())
}

func writeTempPublicKeyFile(publicKey string) (string, func(), error) {
	noop := func() {}
	tmpFile, err := os.CreateTemp("", ".git_signing_key_*")
	if err != nil {
		return "", noop, fmt.Errorf("create temp key file: %w", err)
	}
	keyPath := tmpFile.Name()

	content := strings.TrimRight(publicKey, "\r\n") + "\n"
	if _, err := tmpFile.WriteString(content); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(keyPath)
		return "", noop, fmt.Errorf("write public key: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(keyPath)
		return "", noop, fmt.Errorf("close temp key file: %w", err)
	}

	cleanup := func() {
		_ = os.Remove(keyPath)
	}
	return keyPath, cleanup, nil
}

func resolveSigningNamespace(raw string) (string, error) {
	if raw == "" || raw == defaultSigningNamespace {
		return defaultSigningNamespace, nil
	}
	return "", fmt.Errorf("invalid signing namespace %q", raw)
}
