package docker

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
)

// Enforced Spawn leaves the limits on its session network for deferred workspace creation.
const workspaceLimitsLabel = "devsy.sh/pool-workspace-limits"

var errWorkspaceLimits = errors.New("invalid workspace limits")

func appendWorkspaceLimits(args []string, limits poolconfig.ResourceLimits) []string {
	l := limits.WithDefaults()
	return append(args,
		"--memory", strconv.FormatInt(l.MemoryBytes, 10),
		"--pids-limit", strconv.FormatInt(l.Pids, 10),
		"--cpus", l.CPUString(),
	)
}

func encodeWorkspaceLimits(limits poolconfig.ResourceLimits) string {
	l := limits.WithDefaults()
	return fmt.Sprintf("%d,%d,%d", l.MemoryBytes, l.Pids, l.NanoCPUs)
}

func decodeWorkspaceLimits(labels map[string]string) (poolconfig.ResourceLimits, error) {
	raw, ok := labels[workspaceLimitsLabel]
	if !ok {
		return poolconfig.ResourceLimits{}, nil
	}
	var l poolconfig.ResourceLimits
	n, err := fmt.Sscanf(raw, "%d,%d,%d", &l.MemoryBytes, &l.Pids, &l.NanoCPUs)
	if err != nil || n != 3 || !l.Valid() || encodeWorkspaceLimits(l) != raw {
		return poolconfig.ResourceLimits{}, errWorkspaceLimits
	}
	return l, nil
}
