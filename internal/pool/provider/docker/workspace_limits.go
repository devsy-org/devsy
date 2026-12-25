package docker

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

// Enforced Spawn leaves the limits on its session network for deferred workspace creation.
const workspaceLimitsLabel = "devsy.sh/pool-workspace-limits"

const (
	flagMemory     = "--memory"
	flagMemorySwap = "--memory-swap"
	flagPidsLimit  = "--pids-limit"
	flagCPUs       = "--cpus"
)

var errWorkspaceLimits = errors.New("invalid workspace limits")

func appendWorkspaceLimits(args []string, limits poolconfig.ResourceLimits) []string {
	l := limits.WithDefaults()
	memory := strconv.FormatInt(l.MemoryBytes, 10)
	return append(args,
		flagMemory, memory,
		flagMemorySwap, memory,
		flagPidsLimit, strconv.FormatInt(l.Pids, 10),
		flagCPUs, l.CPUString(),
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
