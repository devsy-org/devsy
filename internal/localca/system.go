package localca

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const (
	osDarwin  = "darwin"
	osWindows = "windows"
)

var ErrNoCertutil = errors.New("certutil is not installed; install the libnss3-tools " +
	"(Debian, Ubuntu), nss-tools (Fedora) or nss (Arch) package and try again")

type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

type System struct {
	OS       string
	Home     string
	DataHome string
	Run      Runner
}

func CurrentSystem() (System, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return System{}, fmt.Errorf("locate the home directory: %w", err)
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	return System{OS: runtime.GOOS, Home: home, DataHome: dataHome, Run: run}, nil
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	// #nosec G204 -- fixed system tools with paths Devsy created
	output, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, err
	}
	if err != nil {
		return output, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

func (s System) Install(ctx context.Context, authority Authority) ([]string, error) {
	switch s.OS {
	case osDarwin:
		return s.installKeychain(ctx, authority)
	case osWindows:
		_, err := s.Run(ctx, "certutil", "-user", "-addstore", "Root", authority.Path())
		return []string{"the Windows certificate store of your user"}, err
	default:
		return s.installNSS(ctx, authority)
	}
}

func (s System) Uninstall(ctx context.Context, authority Authority) error {
	switch s.OS {
	case osDarwin:
		return s.uninstallKeychain(ctx, authority)
	case osWindows:
		return s.uninstallWindows(ctx, authority)
	default:
		return s.uninstallNSS(ctx, authority)
	}
}

func (s System) uninstallWindows(ctx context.Context, authority Authority) error {
	listed, err := s.Run(ctx, "certutil", "-user", "-store", "Root")
	if err != nil {
		return err
	}
	hashes := strings.ToLower(strings.ReplaceAll(string(listed), " ", ""))
	if !strings.Contains(hashes, authority.Thumbprint()) {
		return nil
	}
	_, err = s.Run(ctx, "certutil", "-user", "-delstore", "Root", authority.Thumbprint())
	return err
}

func (s System) loginKeychain(ctx context.Context) (string, error) {
	output, err := s.Run(ctx, "security", "login-keychain")
	if err != nil {
		return "", err
	}
	return strings.Trim(strings.TrimSpace(string(output)), `"`), nil
}

func (s System) installKeychain(ctx context.Context, authority Authority) ([]string, error) {
	keychain, err := s.loginKeychain(ctx)
	if err != nil {
		return nil, err
	}
	_, err = s.Run(ctx, "security", "add-trusted-cert",
		"-r", "trustRoot", "-p", "ssl", "-p", "basic", "-k", keychain, authority.Path())
	return []string{"your login keychain"}, err
}

func (s System) uninstallKeychain(ctx context.Context, authority Authority) error {
	keychain, err := s.loginKeychain(ctx)
	if err != nil {
		return err
	}
	listed, err := s.Run(ctx, "security", "find-certificate", "-a", "-Z", keychain)
	if err != nil {
		return err
	}
	thumbprint := strings.ToUpper(authority.Thumbprint())
	if !strings.Contains(string(listed), thumbprint) {
		return nil
	}
	if _, err := s.Run(ctx, "security", "remove-trusted-cert", authority.Path()); err != nil {
		if !strings.Contains(err.Error(), "could not be found") {
			return err
		}
	}
	_, err = s.Run(ctx, "security", "delete-certificate", "-Z", thumbprint, keychain)
	return err
}

func (s System) nssDatabases() []string {
	patterns := []string{
		filepath.Join(s.Home, ".pki", "nssdb"),
		filepath.Join(s.DataHome, "pki", "nssdb"),
		filepath.Join(s.Home, "snap", "chromium", "current", ".pki", "nssdb"),
		filepath.Join(s.Home, ".var", "app", "*", ".pki", "nssdb"),
		filepath.Join(s.Home, ".mozilla", "firefox", "*"),
		filepath.Join(s.Home, ".config", "mozilla", "firefox", "*"),
		filepath.Join(s.Home, "snap", "firefox", "common", ".mozilla", "firefox", "*"),
		filepath.Join(s.Home, ".var", "app", "org.mozilla.firefox", ".mozilla", "firefox", "*"),
	}
	var databases []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(filepath.Join(pattern, "cert9.db"))
		if err != nil {
			continue
		}
		for _, match := range matches {
			databases = append(databases, filepath.Dir(match))
		}
	}
	slices.Sort(databases)
	return slices.Compact(databases)
}

func (s System) chromeDatabases() []string {
	return []string{
		filepath.Join(s.Home, ".pki", "nssdb"),
		filepath.Join(s.DataHome, "pki", "nssdb"),
	}
}

func (s System) certutil(ctx context.Context, database string, args ...string) error {
	_, err := s.certutilOutput(ctx, database, args...)
	return err
}

func (s System) certutilOutput(
	ctx context.Context,
	database string,
	args ...string,
) ([]byte, error) {
	output, err := s.Run(ctx, "certutil", append([]string{"-d", "sql:" + database}, args...)...)
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNoCertutil
	}
	return output, err
}

func (s System) ensureChromeDatabase(ctx context.Context, databases []string) ([]string, error) {
	if slices.ContainsFunc(s.chromeDatabases(), func(database string) bool {
		return slices.Contains(databases, database)
	}) {
		return databases, nil
	}
	database := s.chromeDatabases()[0]
	if err := os.MkdirAll(database, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", database, err)
	}
	if err := s.certutil(ctx, database, "-N", "--empty-password"); err != nil {
		return nil, err
	}
	return append(databases, database), nil
}

func (s System) installNSS(ctx context.Context, authority Authority) ([]string, error) {
	databases, err := s.ensureChromeDatabase(ctx, s.nssDatabases())
	if err != nil {
		return nil, err
	}
	for _, database := range databases {
		if err := s.certutil(ctx, database,
			"-A", "-t", "C,,", "-n", authority.Name(), "-i", authority.Path(),
		); err != nil {
			return nil, err
		}
	}
	return databases, nil
}

func (s System) uninstallNSS(ctx context.Context, authority Authority) error {
	for _, database := range s.nssDatabases() {
		listed, err := s.certutilOutput(ctx, database, "-L")
		if err != nil {
			return err
		}
		if !strings.Contains(string(listed), authority.Name()) {
			continue
		}
		if err := s.certutil(ctx, database, "-D", "-n", authority.Name()); err != nil {
			return err
		}
	}
	return nil
}
