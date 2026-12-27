//go:build !windows

package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
)

const rootUser = "root"

// StartDockerlessImage replaces this process with command, run as the given user in the
// environment and working directory of the image that was built.
func StartDockerlessImage(imageConfigPath, userName string, command []string) error {
	if len(command) == 0 {
		return errors.New("no command to start")
	}
	image, err := readImageConfig(imageConfigPath)
	if err != nil {
		return fmt.Errorf("read image config: %w", err)
	}

	account, err := lookupContainerUser(startUser(userName, image.Config.User))
	if err != nil {
		return err
	}
	if err := enterWorkingDir(image.Config.WorkingDir); err != nil {
		return err
	}

	path, err := exec.LookPath(command[0])
	if err != nil {
		return fmt.Errorf("find command: %w", err)
	}
	if err := account.become(); err != nil {
		return err
	}
	// #nosec G204 -- the command comes from the devcontainer configuration by design
	return syscall.Exec(path, command, account.environ(image.Config.Env))
}

// startUser returns the user to start as. The requested user comes without the group that
// the image may set for it.
func startUser(requested, imageUser string) string {
	if requested == "" || strings.HasPrefix(imageUser, requested+":") {
		return imageUser
	}
	return requested
}

func enterWorkingDir(dir string) error {
	if dir == "" {
		dir = "/"
	}
	// #nosec G301 -- the container user needs access to the image's working directory
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create working directory: %w", err)
	}
	return os.Chdir(dir)
}

type containerAccount struct {
	uid, gid int
	groups   []int
	home     string
}

// environ returns the environment of the image, which may set its own HOME.
func (a *containerAccount) environ(imageEnv []string) []string {
	// exec.Cmd keeps only the last value of each variable, syscall.Exec would pass them all.
	cmd := exec.Cmd{Env: append([]string{"HOME=" + a.home}, imageEnv...)}
	return cmd.Environ()
}

// lookupContainerUser resolves the forms that a Dockerfile's USER allows: a user or user ID,
// optionally followed by a colon and a group or group ID.
func lookupContainerUser(name string) (*containerAccount, error) {
	name, group, _ := strings.Cut(name, ":")
	if name == "" {
		name = rootUser
	}
	account, err := lookupAccount(name)
	if err != nil || group == "" {
		return account, err
	}
	if account.gid, err = lookupGroupID(group); err != nil {
		return nil, err
	}
	// Like in Docker, an explicit group replaces all groups of the user.
	account.groups = nil
	return account, nil
}

func lookupGroupID(name string) (int, error) {
	found, err := user.LookupGroup(name)
	if err != nil {
		if id, ok := parseID(name); ok {
			return id, nil
		}
		return 0, fmt.Errorf("look up container group %q: %w", name, err)
	}
	return strconv.Atoi(found.Gid)
}

func parseID(value string) (int, bool) {
	id, err := strconv.ParseUint(value, 10, 31)
	return int(id), err == nil
}

func lookupAccount(name string) (*containerAccount, error) {
	found, err := user.Lookup(name)
	if err != nil {
		if found, err = user.LookupId(name); err != nil {
			if uid, ok := parseID(name); ok {
				// Like in Docker, a user ID needs no account.
				return &containerAccount{uid: uid, home: "/"}, nil
			}
			return nil, fmt.Errorf("look up container user %q: %w", name, err)
		}
	}

	account := &containerAccount{home: found.HomeDir, groups: supplementaryGroups(found)}
	if account.home == "" {
		account.home = "/root"
	}
	if account.uid, err = strconv.Atoi(found.Uid); err != nil {
		return nil, fmt.Errorf("parse uid: %w", err)
	}
	if account.gid, err = strconv.Atoi(found.Gid); err != nil {
		return nil, fmt.Errorf("parse gid: %w", err)
	}
	return account, nil
}

// supplementaryGroups returns the groups it can find, the user also works without them.
func supplementaryGroups(account *user.User) []int {
	ids, _ := account.GroupIds()
	groups := make([]int, 0, len(ids))
	for _, id := range ids {
		if gid, err := strconv.Atoi(id); err == nil {
			groups = append(groups, gid)
		}
	}
	return groups
}

func (a *containerAccount) become() error {
	err := syscall.Setgroups(a.groups)
	if a.uid == os.Getuid() && a.gid == os.Getgid() {
		// An unprivileged agent can't change its groups, but already runs as the user.
		return nil
	}
	if err != nil {
		return fmt.Errorf("set groups: %w", err)
	}
	if err := syscall.Setgid(a.gid); err != nil {
		return fmt.Errorf("set gid: %w", err)
	}
	if err := syscall.Setuid(a.uid); err != nil {
		return fmt.Errorf("set uid: %w", err)
	}
	return nil
}
