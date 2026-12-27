package oskeyring

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

const checkTimeout = 10 * time.Second

func writable() bool {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "default-keychain", "-d", "user").
		Output()
	if err != nil {
		return false
	}

	return keychainExists(string(out))
}

func keychainExists(output string) bool {
	path := strings.Trim(strings.TrimSpace(output), `"`)
	if path == "" {
		return false
	}
	_, err := os.Stat(path)

	return err == nil
}
