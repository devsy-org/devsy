package gitsshsigning

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	userValue = "[user]"
	gpg       = "[gpg]"
	commit    = "[commit]"
	chmodTool = "chmod"
)

const (
	cfgUserName    = "\tname = Test User"
	cfgSignProgram = "\tprogram = devsy-ssh-signature"
	cfgFormatSSH   = "\tformat = ssh"
	cfgGPGSign     = "\tgpgsign = true"
)

type HelperTestSuite struct {
	suite.Suite
}

func TestHelperSuite(t *testing.T) {
	suite.Run(t, new(HelperTestSuite))
}

func (s *HelperTestSuite) TestRemoveSignatureHelper_PreservesUnrelatedGpgConfig() {
	input := strings.Join([]string{
		userValue, cfgUserName, "\temail = test@example.com",
		sectionHeaderGpgSSH, cfgSignProgram,
		gpg, cfgFormatSSH, "\tprogram = /usr/bin/gpg2",
		commit, cfgGPGSign,
		userValue, "\tsigningkey = /path/to/key",
	}, "\n")

	result := removeSignatureHelper(input)

	assert.NotContains(s.T(), result, "devsy-ssh-signature")
	assert.Contains(s.T(), result, userValue)
	assert.Contains(s.T(), result, commit)
	assert.Contains(s.T(), result, "program = /usr/bin/gpg2")
	assert.NotContains(s.T(), result, "format = ssh")
}

func (s *HelperTestSuite) TestRemoveSignatureHelper_RemovesDevsySections() {
	input := strings.Join([]string{
		userValue, cfgUserName,
		sectionHeaderGpgSSH, cfgSignProgram,
		gpg, cfgFormatSSH,
		userValue, "\tsigningkey = /path/to/key",
	}, "\n")

	result := removeSignatureHelper(input)

	assert.NotContains(s.T(), result, "devsy-ssh-signature")
	assert.NotContains(s.T(), result, "format = ssh")
	assert.Contains(s.T(), result, "Test User")
}

func (s *HelperTestSuite) TestRemoveSignatureHelper_NoGpgSections() {
	input := "[user]\n\tname = Test User\n\temail = test@example.com"

	result := removeSignatureHelper(input)

	assert.Equal(s.T(), input, result)
}

func (s *HelperTestSuite) TestRemoveSignatureHelper_PreservesUserOwnedGpgSSHKeys() {
	input := strings.Join([]string{
		userValue, cfgUserName,
		sectionHeaderGpgSSH, cfgSignProgram,
		"\tallowedSignersFile = ~/.ssh/allowed_signers",
		commit, cfgGPGSign,
	}, "\n")

	result := removeSignatureHelper(input)

	assert.NotContains(s.T(), result, "devsy-ssh-signature")
	assert.Contains(s.T(), result, sectionHeaderGpgSSH,
		"section header should be preserved when user keys remain")
	assert.Contains(s.T(), result, "allowedSignersFile",
		"user-owned key should be preserved")
	assert.Contains(s.T(), result, commit)
}

func (s *HelperTestSuite) TestRemoveSignatureHelper_PreservesUserOwnedSigningKey() {
	// A [user] section with name + signingkey is user-owned; only the
	// devsy-appended [user] section (signingkey-only) should be dropped.
	input := strings.Join([]string{
		userValue, cfgUserName, "\tsigningkey = /my/gpg-key",
		sectionHeaderGpgSSH, cfgSignProgram,
		gpg, cfgFormatSSH,
		userValue, "\tsigningkey = /devsy/injected-key",
	}, "\n")

	result := removeSignatureHelper(input)

	assert.Contains(s.T(), result, "signingkey = /my/gpg-key",
		"user-owned signingkey must be preserved")
	assert.NotContains(s.T(), result, "/devsy/injected-key",
		"devsy-only [user] section should be removed")
	assert.Contains(s.T(), result, "Test User")
}

func TestUpdateGitConfig_Idempotent(t *testing.T) {
	dir := t.TempDir()
	gitConfigPath := filepath.Join(dir, ".gitconfig")

	// First call: writes signing config
	err := updateGitConfig(gitConfigPath, "", "/path/to/key.pub")
	require.NoError(t, err)

	content1, err := os.ReadFile(gitConfigPath) // #nosec G304 -- test path from t.TempDir
	require.NoError(t, err)
	assert.Contains(t, string(content1), "program = devsy-ssh-signature")
	assert.Contains(t, string(content1), "signingkey = /path/to/key.pub")

	// Second call with same config: should be a no-op
	err = updateGitConfig(gitConfigPath, "", "/path/to/key.pub")
	require.NoError(t, err)

	content2, err := os.ReadFile(gitConfigPath) // #nosec G304 -- test path from t.TempDir
	require.NoError(t, err)
	assert.Equal(t, string(content1), string(content2), "second call should not duplicate config")
}

func TestUpdateGitConfig_DifferentKey(t *testing.T) {
	dir := t.TempDir()
	gitConfigPath := filepath.Join(dir, ".gitconfig")

	// First call with key A
	err := updateGitConfig(gitConfigPath, "", "/path/to/keyA.pub")
	require.NoError(t, err)

	// Second call with key B: should update to the new key
	err = updateGitConfig(gitConfigPath, "", "/path/to/keyB.pub")
	require.NoError(t, err)

	content, err := os.ReadFile(gitConfigPath) // #nosec G304 -- test path from t.TempDir
	require.NoError(t, err)
	assert.Contains(t, string(content), "program = devsy-ssh-signature")
	assert.Contains(t, string(content), "signingkey = /path/to/keyB.pub",
		"key should be updated to the new value")
	assert.NotContains(t, string(content), "keyA",
		"old key should be replaced")
}

func (s *HelperTestSuite) TestRemoveSignatureHelper_DropsEmptyGpgSSHSection() {
	input := strings.Join([]string{
		userValue, cfgUserName,
		sectionHeaderGpgSSH, cfgSignProgram,
		commit, cfgGPGSign,
	}, "\n")

	result := removeSignatureHelper(input)

	assert.NotContains(s.T(), result, "devsy-ssh-signature")
	assert.NotContains(s.T(), result, sectionHeaderGpgSSH,
		"empty section should be dropped entirely")
	assert.Contains(s.T(), result, commit)
}

func TestUpdateGitConfig_WindowsBackslashPathQuotingAndCleanRemoval(t *testing.T) {
	dir := t.TempDir()
	gitConfigPath := filepath.Join(dir, ".gitconfig")
	initial := "[user]\n\tname = Test User\n\temail = test@example.com"
	require.NoError(t, os.WriteFile(gitConfigPath, []byte(initial), 0o600))

	winKeyPath := `C:\Users\alice\.ssh\git_signing_ed25519`
	require.NoError(t, updateGitConfig(gitConfigPath, "", winKeyPath))

	content, err := os.ReadFile(gitConfigPath) // #nosec G304 -- test path from t.TempDir
	require.NoError(t, err)
	assert.Contains(
		t,
		string(content),
		`signingkey = "C:\\Users\\alice\\.ssh\\git_signing_ed25519"`,
	)

	//nolint:gosec // test-only git config verification
	out, err := exec.Command(
		"git",
		"config",
		"--file",
		gitConfigPath,
		"--get",
		"user.signingkey",
	).CombinedOutput()
	require.NoError(t, err, "git config failed to parse quoted path: %s", string(out))
	assert.Equal(t, winKeyPath, strings.TrimSpace(string(out)))

	cleaned := removeSignatureHelper(string(content))
	assert.NotContains(t, cleaned, "git_signing_ed25519")
	assert.NotContains(t, cleaned, "devsy-ssh-signature")
	assert.Equal(t, initial, cleaned)
}

func TestFormatGitConfigValue_QuotesOnlySpecialCharacters(t *testing.T) {
	unixPath := "/Users/alice/.ssh/id_ed25519"
	assert.Equal(t, unixPath, formatGitConfigValue(unixPath))
	assert.Equal(
		t,
		testSyntheticPublicKey,
		formatGitConfigValue(testSyntheticPublicKey),
	)
	assert.Equal(
		t,
		`"/path/with \"quotes\"/key"`,
		formatGitConfigValue(`/path/with "quotes"/key`),
	)
	assert.Equal(
		t,
		"\"/path/with\r\\ninjected\"",
		formatGitConfigValue("/path/with\r\ninjected"),
	)
	hashAndSemiPath := "/Users/alice/c#-app;v2/.ssh/git_signing_ed25519"
	assert.Equal(t, `"`+hashAndSemiPath+`"`, formatGitConfigValue(hashAndSemiPath))

	gitConfigPath := filepath.Join(t.TempDir(), ".gitconfig")
	require.NoError(t, updateGitConfig(gitConfigPath, "", hashAndSemiPath))
	//nolint:gosec // test-only git config verification
	out, err := exec.Command(
		"git",
		"config",
		"--file",
		gitConfigPath,
		"--get",
		"user.signingkey",
	).CombinedOutput()
	require.NoError(t, err, "git config failed on #/; path: %s", string(out))
	assert.Equal(t, hashAndSemiPath, strings.TrimSpace(string(out)))

	crPath := "/tmp/a\r\nb/key"
	crConfigPath := filepath.Join(t.TempDir(), ".gitconfig")
	require.NoError(t, updateGitConfig(crConfigPath, "", crPath))
	//nolint:gosec // test-only git config verification
	crOut, err := exec.Command(
		"git",
		"config",
		"--file",
		crConfigPath,
		"--get",
		"user.signingkey",
	).Output()
	require.NoError(t, err)
	assert.Equal(t, crPath, strings.TrimSuffix(string(crOut), "\n"))
}

func TestRootCommand_UsesSudoOnlyWhenNotRoot(t *testing.T) {
	assert.Equal(
		t,
		[]string{chmodTool, "+x", "helper"},
		rootCommand(0, chmodTool, "+x", "helper").Args,
	)
	assert.Equal(
		t,
		[]string{"sudo", chmodTool, "+x", "helper"},
		rootCommand(1000, chmodTool, "+x", "helper").Args,
	)
}
