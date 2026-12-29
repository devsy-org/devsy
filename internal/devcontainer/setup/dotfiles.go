package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	copy2 "github.com/devsy-org/devsy/internal/fscopy"
	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/log"
)

// PhaseDotfiles is a synthetic lifecycle phase for dotfiles installation.
// Per the devcontainer spec, dotfiles run after postCreateCommand and
// before postStartCommand.
const PhaseDotfiles LifecyclePhase = "dotfilesInstall"

// RunDotfiles clones the dotfiles repository and runs the install script
// inside the container. It is a no-op when repo is empty. The caller is
// responsible for marker-file checks.
func RunDotfiles(ctx context.Context, cfg DotfilesConfig) error {
	if cfg.Repository == "" {
		return nil
	}

	log.Debugf("Installing dotfiles from %s (user=%s)", cfg.Repository, cfg.RemoteUser)

	targetDir, err := dotfilesTargetDir(cfg.RemoteUser, cfg.TargetPath)
	if err != nil {
		return err
	}

	if cfg.TargetPath != "" {
		if err := checkCustomDotfilesTarget(cfg.RemoteUser, targetDir); err != nil {
			return err
		}
	}

	if err := cloneDotfiles(ctx, cfg.Repository, targetDir, cfg.Submodules); err != nil {
		return err
	}

	// Chown the cloned dotfiles to the remote user so they are accessible
	// when the user SSHes into the container.
	if cfg.RemoteUser != "" {
		if err := copy2.ChownR(targetDir, cfg.RemoteUser); err != nil {
			log.Warnf("chown dotfiles dir: %v", err)
		}
	}

	return installDotfiles(ctx, cfg, targetDir)
}

func dotfilesTargetDir(remoteUser, targetPath string) (string, error) {
	if filepath.IsAbs(targetPath) {
		return filepath.Clean(targetPath), nil
	}
	home, err := command.GetHome(remoteUser)
	if err != nil {
		return "", fmt.Errorf("resolve home for user %q: %w", remoteUser, err)
	}
	if targetPath == "" {
		targetPath = "dotfiles"
	}
	if targetPath == "~" {
		return home, nil
	}
	return filepath.Join(home, strings.TrimPrefix(targetPath, "~/")), nil
}

func checkCustomDotfilesTarget(remoteUser, targetDir string) error {
	home, err := command.GetHome(remoteUser)
	if err != nil {
		return fmt.Errorf("resolve home for user %q: %w", remoteUser, err)
	}
	target, err := os.Stat(targetDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect dotfiles target: %w", err)
	}
	if homeInfo, err := os.Stat(home); err == nil && os.SameFile(target, homeInfo) {
		return fmt.Errorf("dotfiles target %s is the home directory", targetDir)
	}
	return checkDotfilesContents(targetDir)
}

func checkDotfilesContents(targetDir string) error {
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		return fmt.Errorf("read dotfiles target: %w", err)
	}
	if len(entries) == 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(targetDir, ".git")); err != nil {
		return fmt.Errorf("dotfiles target %s is not empty and is not a git checkout", targetDir)
	}
	return nil
}

func cloneDotfiles(ctx context.Context, repo, targetDir string, submodules bool) error {
	if entries, err := os.ReadDir(targetDir); err == nil && len(entries) > 0 {
		log.Debug("dotfiles already cloned, skipping")
		return nil
	}

	log.Debugf("Cloning dotfiles %s", repo)
	gitInfo := git.NormalizeRepository(repo)
	var options []git.Option
	if submodules {
		options = append(options, git.WithRecursiveSubmodules())
	}
	return git.At(targetDir, git.WithStrictHostKeyChecking(false)).
		CloneFromInfo(ctx, gitInfo, "", options...)
}

func installDotfiles(
	ctx context.Context,
	cfg DotfilesConfig,
	targetDir string,
) error {
	if err := os.Chdir(targetDir); err != nil {
		return fmt.Errorf("enter dotfiles directory: %w", err)
	}

	if cfg.InstallScript != "" {
		return runDotfilesScript(ctx, cfg.InstallScript, cfg.RemoteUser)
	}

	return runKnownDotfilesScripts(ctx, cfg.RemoteUser)
}

func runDotfilesScript(ctx context.Context, script, remoteUser string) error {
	log.Debugf("Executing dotfiles install script %s", script)
	p := "./" + strings.TrimPrefix(script, "./")

	if err := ensureDotfileExecutable(ctx, p); err != nil {
		return err
	}

	return execDotfilesCmd(ctx, p, remoteUser)
}

var knownInstallScripts = []string{
	"./install.sh",
	"./install",
	"./bootstrap.sh",
	"./bootstrap",
	"./script/bootstrap",
	"./setup.sh",
	"./setup",
	"./setup/setup",
}

func runKnownDotfilesScripts(ctx context.Context, remoteUser string) error {
	scripts := slices.DeleteFunc(
		slices.Clone(knownInstallScripts),
		func(p string) bool {
			_, err := os.Stat(p)
			return os.IsNotExist(err)
		},
	)

	for _, s := range scripts {
		if err := ensureDotfileExecutable(ctx, s); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if err := execDotfilesCmd(ctx, s, remoteUser); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		log.Debug("dotfiles install script executed")
		return nil
	}

	log.Debug("No install script found, linking dotfiles")
	return linkAllDotfiles(remoteUser)
}

func linkAllDotfiles(remoteUser string) error {
	pwd, err := os.Getwd()
	if err != nil {
		return err
	}

	files, err := os.ReadDir(".")
	if err != nil {
		return err
	}

	home, err := command.GetHome(remoteUser)
	if err != nil {
		return fmt.Errorf("resolve home for user %q: %w", remoteUser, err)
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), ".") || f.IsDir() {
			continue
		}
		src := filepath.Join(pwd, f.Name())
		dest := filepath.Join(home, f.Name())
		if err := linkDotfile(src, dest); err != nil {
			return err
		}
	}
	return nil
}

func linkDotfile(src, dest string) error {
	log.Debugf("linking %s in home", filepath.Base(dest))
	cleanDest := filepath.Clean(dest)
	if _, err := os.Lstat(cleanDest); err == nil {
		_ = os.Remove(cleanDest) // #nosec G703 -- user dotfile path
	}
	return os.Symlink(src, cleanDest)
}

func ensureDotfileExecutable(ctx context.Context, path string) error {
	// #nosec G204 -- user-provided dotfile install script path
	checkCmd := exec.CommandContext(ctx, "test", "-f", path)
	if err := checkCmd.Run(); err != nil {
		return fmt.Errorf("install script %s not found: %w", path, err)
	}

	// #nosec G204 -- user-provided dotfile install script path
	chmodCmd := exec.CommandContext(ctx, "chmod", "+x", path)
	if err := chmodCmd.Run(); err != nil {
		return fmt.Errorf("chmod +x %s: %w", path, err)
	}
	return nil
}

func execDotfilesCmd(ctx context.Context, script, remoteUser string) error {
	writer := log.Writer(log.LevelInfo)

	currentUser, err := user.Current()
	if err != nil {
		return fmt.Errorf("get current user: %w", err)
	}

	var cmd *exec.Cmd
	if remoteUser != "" && remoteUser != currentUser.Username {
		// Run the install script as the remote user, matching the official
		// devcontainer CLI behaviour.
		// #nosec G204 -- user-provided dotfile install script path
		cmd = exec.CommandContext(ctx, "su", remoteUser, "-c", script)
	} else {
		cmd = exec.CommandContext(ctx, script)
	}
	cmd.Stdout = writer
	cmd.Stderr = writer
	return cmd.Run()
}
