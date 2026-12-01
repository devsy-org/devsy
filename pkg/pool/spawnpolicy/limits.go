package spawnpolicy

import (
	"math/big"
	"strconv"

	"github.com/docker/go-units"
)

const (
	gib = 1 << 30

	MaxMemoryBytes = 16 * gib
	MaxPids        = 4096
	NanoPerCPU     = 1_000_000_000
	MaxNanoCPUs    = 16 * NanoPerCPU

	flagMemory = "memory"
)

var byteLimits = map[string]int64{
	flagMemory:           MaxMemoryBytes,
	"memory-swap":        32 * gib,
	"memory-reservation": 16 * gib,
	"shm-size":           4 * gib,
}

// limit refuses a resource value that is unset, unbounded, unparseable or over its cap.
// Docker treats 0 and -1 as no limit, so both fail.
func (c *collector) limit(f flag, field string) {
	if ok, limited := withinLimit(f); limited && !ok {
		c.add(ReasonResourceLimit, field)
	}
}

func withinLimit(f flag) (ok, limited bool) {
	if maxBytes, sized := byteLimits[f.name]; sized {
		return withinBytes(f.value, maxBytes), true
	}
	switch f.name {
	case "pids-limit":
		n, err := strconv.ParseInt(f.value, 0, 64)
		return err == nil && n >= 1 && n <= MaxPids, true
	case "cpus":
		return ParseNanoCPUs(f.value) != 0, true
	}
	return false, false
}

// withinBytes uses Docker's own parser so both read the same number. A size under one
// byte rounds to zero, which Docker treats as no limit.
func withinBytes(value string, maxBytes int64) bool {
	n, err := units.RAMInBytes(value)
	return err == nil && n >= 1 && n <= maxBytes
}

// ParseNanoCPUs mirrors Docker's precision and returns zero outside the pool's cap.
func ParseNanoCPUs(value string) int64 {
	r, ok := new(big.Rat).SetString(value)
	if !ok {
		return 0
	}
	nano := r.Mul(r, big.NewRat(NanoPerCPU, 1))
	if !nano.IsInt() || nano.Sign() <= 0 || nano.Cmp(big.NewRat(MaxNanoCPUs, 1)) > 0 {
		return 0
	}
	return nano.Num().Int64()
}
