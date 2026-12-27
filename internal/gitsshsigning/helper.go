package gitsshsigning

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/file"
	"github.com/devsy-org/devsy/pkg/command"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	HelperScript = `#!/bin/bash

devsy internal agent git-ssh-signature "$@"
`
)

var (
	GitConfigTemplate = `
[gpg "ssh"]
	program = ` + pkgconfig.SSHSignatureHelperName + `
[gpg]
	format = ssh
[user]
	signingkey = %s
`
	gitConfigValueEscaper = strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"\n", `\n`,
		"\t", `\t`,
	)
)

// ConfigureHelper sets up the Git SSH signing helper script and updates the Git configuration for the specified user.
//
// This function:
// - sets user.signingkey git config
// - creates a wrapper script for calling git-ssh-signature
// - users this script as gpg.ssh.program
// This is needed since git expects `gpg.ssh.program` to be an executable.
func ConfigureHelper(userName, gitSigningKey string) error {
	log.Debug("creating helper script")
	if err := createHelperScript(); err != nil {
		return err
	}
	log.Debugf("helper script created. making it executable.")
	if err := makeScriptExecutable(); err != nil {
		return err
	}
	log.Debugf("script executable. getting config path.")
	gitConfigPath, err := getGitConfigPath(userName)
	if err != nil {
		return err
	}
	log.Debugf("got config path: %v", gitConfigPath)
	if err := updateGitConfig(gitConfigPath, userName, gitSigningKey); err != nil {
		log.Errorf("failed updating git configuration: %v", err)
		return err
	}

	return nil
}

// RemoveHelper removes the git SSH signing helper script and any related configuration.
func RemoveHelper(userName string) error {
	if err := os.Remove(pkgconfig.SSHSignatureHelperPath); err != nil && !os.IsNotExist(err) {
		return err
	}

	gitConfigPath, err := getGitConfigPath(userName)
	if err != nil {
		return err
	}

	if err := removeGitConfigHelper(gitConfigPath, userName); err != nil {
		return err
	}

	return nil
}

func createHelperScript() error {
	// we do it this way instead of os.Create because we may need sudo
	cmd := rootCommand(
		os.Geteuid(),
		"bash",
		"-c",
		fmt.Sprintf("echo '%s' > %s", HelperScript, pkgconfig.SSHSignatureHelperPath),
	)
	if err := cmd.Run(); err != nil {
		return err
	}
	return nil
}

func makeScriptExecutable() error {
	cmd := rootCommand(os.Geteuid(), "chmod", "+x", pkgconfig.SSHSignatureHelperPath)
	return cmd.Run()
}

// rootCommand only uses sudo when euid isn't root, because images that run as root often don't have it.
func rootCommand(euid int, args ...string) *exec.Cmd {
	if euid != 0 {
		args = append([]string{"sudo"}, args...)
	}
	//nolint:gosec,noctx // short local setup commands with internal args
	return exec.Command(args[0], args[1:]...)
}

func getGitConfigPath(userName string) (string, error) {
	homeDir, err := command.GetHome(userName)
	if err != nil {
		return "", err
	}
	return filepath.Join(homeDir, ".gitconfig"), nil
}

func updateGitConfig(gitConfigPath, userName, gitSigningKey string) error {
	configContent, err := readGitConfig(gitConfigPath)
	if err != nil {
		return err
	}

	// Always remove any existing devsy-managed signing config and rewrite
	// with the current key. The previous guard (checking whether the program
	// line already existed) would silently skip key updates after unclean
	// shutdowns or key rotations.
	newConfig := fmt.Sprintf(GitConfigTemplate, formatGitConfigValue(gitSigningKey))
	newContent := removeSignatureHelper(configContent) + newConfig
	if err := writeGitConfig(gitConfigPath, newContent, userName); err != nil {
		return err
	}

	return nil
}

func formatGitConfigValue(val string) string {
	if !strings.ContainsAny(val, "\\\"\n\r\t#;") && strings.TrimSpace(val) == val {
		return val
	}
	return `"` + gitConfigValueEscaper.Replace(val) + `"`
}

func readGitConfig(gitConfigPath string) (string, error) {
	out, err := os.ReadFile(gitConfigPath) //nolint:gosec // path is the user git config
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return string(out), nil
}

func writeGitConfig(gitConfigPath, content, userName string) error {
	if err := os.WriteFile(gitConfigPath, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write git config: %w", err)
	}
	return file.Chown(userName, gitConfigPath)
}

func removeGitConfigHelper(gitConfigPath, userName string) error {
	configContent, err := readGitConfig(gitConfigPath)
	if err != nil {
		return err
	}

	newContent := removeSignatureHelper(configContent)
	if err := writeGitConfig(gitConfigPath, newContent, userName); err != nil {
		return err
	}

	return nil
}

type sectionKind int

const (
	sectionNone sectionKind = iota
	sectionGpgSSH
	sectionGpg
	sectionUser
)

const (
	sectionHeaderGpgSSH = `[gpg "ssh"]`
	sectionHeaderGpg    = "[gpg]"
	sectionHeaderUser   = "[user]"
)

type gitConfigFilter struct {
	current sectionKind
	buf     []string
	out     []string
}

func removeSignatureHelper(content string) string {
	f := &gitConfigFilter{current: sectionNone}
	for line := range strings.Lines(content) {
		// Trim only the LF so a CRLF file keeps its \r and is not rewritten to
		// LF on the lines this filter passes through unchanged.
		f.process(strings.TrimRight(line, "\n"))
	}
	f.flush()

	return strings.Join(f.out, "\n")
}

func (f *gitConfigFilter) process(line string) {
	trimmed := strings.TrimSpace(line)

	if isSectionHeader(trimmed) {
		if f.current != sectionNone {
			f.flush()
		}
		f.current = sectionFor(trimmed)
		if f.current != sectionNone {
			f.buf = append(f.buf, line)
			return
		}
	}

	if f.current != sectionNone {
		f.buf = append(f.buf, line)
		return
	}

	f.out = append(f.out, line)
}

func (f *gitConfigFilter) flush() {
	switch f.current {
	case sectionGpgSSH:
		f.out = append(f.out, filterSection(f.buf, func(trimmed string) bool {
			return strings.HasPrefix(trimmed, "program = "+pkgconfig.SSHSignatureHelperName)
		})...)
	case sectionGpg:
		f.out = append(f.out, filterSection(f.buf, func(trimmed string) bool {
			return strings.HasPrefix(trimmed, "format = ssh")
		})...)
	case sectionUser:
		// Only strip [user] sections that contain nothing but signingkey
		// entries - these are the ones appended by GitConfigTemplate.
		// Sections with other entries (name, email, etc.) are user-owned
		// and must be preserved intact to avoid data loss.
		if !isDevsyOnlyUserSection(f.buf) {
			f.out = append(f.out, f.buf...)
		}
	}
	f.buf = nil
}

func sectionFor(trimmed string) sectionKind {
	switch trimmed {
	case sectionHeaderGpgSSH:
		return sectionGpgSSH
	case sectionHeaderGpg:
		return sectionGpg
	case sectionHeaderUser:
		return sectionUser
	default:
		return sectionNone
	}
}

func isSectionHeader(trimmed string) bool {
	return len(trimmed) > 0 && trimmed[0] == '['
}

// isDevsyOnlyUserSection returns true when a buffered [user] section contains
// nothing but signingkey entries. Such sections are appended by GitConfigTemplate
// and are safe to remove. Sections with other entries (name, email, etc.) belong
// to the user and must be preserved.
func isDevsyOnlyUserSection(lines []string) bool {
	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "signingkey = ") {
			return false
		}
	}
	return true
}

// filterSection removes lines matching the predicate from a buffered section.
// Returns the header + remaining lines, or nil if no lines remain after filtering.
func filterSection(lines []string, isManaged func(string) bool) []string {
	if len(lines) == 0 {
		return nil
	}
	var kept []string
	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if !isManaged(trimmed) {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return append([]string{lines[0]}, kept...)
}
