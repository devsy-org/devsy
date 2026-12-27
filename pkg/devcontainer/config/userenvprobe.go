package config

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/shell"
	"github.com/devsy-org/devsy/pkg/log"
)

type UserEnvProbe string

const (
	LoginInteractiveShellProbe UserEnvProbe = "loginInteractiveShell"
	LoginShellProbe            UserEnvProbe = "loginShell"
	InteractiveShellProbe      UserEnvProbe = "interactiveShell"
	NoneProbe                  UserEnvProbe = "none"

	DefaultUserEnvProbe UserEnvProbe = LoginInteractiveShellProbe
)

func NewUserEnvProbe(probe string) (UserEnvProbe, error) {
	switch probe {
	case string(LoginInteractiveShellProbe):
		return LoginInteractiveShellProbe, nil
	case string(LoginShellProbe):
		return LoginShellProbe, nil
	case string(InteractiveShellProbe):
		return InteractiveShellProbe, nil
	case string(NoneProbe):
		return NoneProbe, nil
	case "":
		return DefaultUserEnvProbe, nil
	default:
		return "", fmt.Errorf("invalid userEnvProbe %q, supported are %q", probe,
			strings.Join([]string{
				string(LoginInteractiveShellProbe),
				string(LoginShellProbe),
				string(InteractiveShellProbe),
				string(NoneProbe),
			}, ","))
	}
}

func ProbeUserEnv(
	ctx context.Context,
	probe string,
	userName string,
) (map[string]string, error) {
	userEnvProbe := resolveUserEnvProbe(probe)
	if userEnvProbe == NoneProbe {
		return map[string]string{}, nil
	}

	preferredShell, err := shell.GetShell(userName)
	if err != nil {
		return nil, fmt.Errorf("find shell for user %s: %w", userName, err)
	}

	probedEnv := probeUserEnvWithFallback(ctx, userEnvProbe, preferredShell, userName)
	if probedEnv == nil {
		probedEnv = map[string]string{}
	}

	return probedEnv, nil
}

func resolveUserEnvProbe(probe string) UserEnvProbe {
	userEnvProbe, err := NewUserEnvProbe(probe)
	if err != nil {
		log.Warnf("Get user env probe: %v", err)
		log.Warnf("Falling back to default user env probe: %s", DefaultUserEnvProbe)
		return DefaultUserEnvProbe
	}

	return userEnvProbe
}

func probeUserEnvWithFallback(
	ctx context.Context,
	userEnvProbe UserEnvProbe,
	preferredShell []string,
	userName string,
) map[string]string {
	target := probeTarget{userEnvProbe, preferredShell, userName}
	log.Debugf(
		"running user env probe with shell %q, probe %q, user %q and command %q",
		strings.Join(preferredShell, " "),
		string(userEnvProbe),
		userName,
		"cat /proc/self/environ",
	)

	probedEnv, err := doProbe(ctx, target, "cat /proc/self/environ", '\x00')
	if err == nil {
		return probedEnv
	}

	log.Debugf(
		"running user env probe with shell %q, probe %q, user %q and command %q",
		strings.Join(preferredShell, " "),
		string(userEnvProbe),
		userName,
		"printenv",
	)

	newProbedEnv, newErr := doProbe(ctx, target, "printenv", '\n')
	if newErr != nil {
		log.Warnf("failed to probe user environment variables: %v, %v", err, newErr)
		return probedEnv
	}

	return newProbedEnv
}

func parseProbeOutput(out []byte, sep byte) map[string]string {
	// Parse NUL-separated NAME=VALUE entries robustly.
	entries := bytes.Split(out, []byte{sep})
	retEnv := make(map[string]string, len(entries))

	for _, e := range entries {
		if len(e) == 0 {
			// Skip trailing NUL or empty entry.
			continue
		}
		// Split on first '=' only.
		name, value, ok := bytes.Cut(e, []byte{'='})
		if !ok || len(name) == 0 {
			log.Debugf("failed to parse env entry: %q", string(e))
			continue
		}
		// Do NOT TrimSpace; values may intentionally start/end with whitespace/newlines.
		retEnv[string(name)] = string(value)
	}

	return retEnv
}

type probeTarget struct {
	userEnvProbe   UserEnvProbe
	preferredShell []string
	userName       string
}

func doProbe(
	ctx context.Context,
	target probeTarget,
	probeCmd string,
	sep byte,
) (map[string]string, error) {
	args := target.preferredShell
	args = append(args, getShellArgs(target.userEnvProbe, probeCmd)...)

	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	//nolint:gosec // probe command comes from the devcontainer config by design
	cmd := exec.CommandContext(
		timeoutCtx,
		args[0],
		args[1:]...) //nolint:gosec // probe command comes from the devcontainer config by design

	err := PrepareCmdUser(cmd, target.userName)
	if err != nil {
		return nil, fmt.Errorf("prepare probe: %w", err)
	}

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("probe user env: %w", err)
	}

	retEnv := parseProbeOutput(out, sep)

	delete(retEnv, "PWD")

	return retEnv, nil
}

func getShellArgs(userEnvProbe UserEnvProbe, command string) []string {
	args := []string{}
	switch userEnvProbe {
	case LoginInteractiveShellProbe:
		args = append(args, "-lic")
	case LoginShellProbe:
		args = append(args, "-lc")
	case InteractiveShellProbe:
		args = append(args, "-ic")
	// shouldn't happen, added just for linting
	case NoneProbe:
		args = append(args, "-c")
	default:
		args = append(args, "-c")
	}
	args = append(args, command)

	return args
}
