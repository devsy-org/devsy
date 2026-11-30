package spawnpolicy

import (
	"math/big"
	"strconv"

	"github.com/docker/go-units"
)

const (
	gib        = 1 << 30
	maxPids    = 4096
	maxCPUs    = 16
	nanoPerCPU = 1e9

	flagMemory = "memory"
)

var byteLimits = map[string]int64{
	flagMemory:           16 * gib,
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
		return err == nil && n >= 1 && n <= maxPids, true
	case "cpus":
		return withinCPUs(f.value), true
	}
	return false, false
}

// withinBytes uses Docker's own parser so both read the same number. A size under one
// byte rounds to zero, which Docker treats as no limit.
func withinBytes(value string, maxBytes int64) bool {
	n, err := units.RAMInBytes(value)
	return err == nil && n >= 1 && n <= maxBytes
}

// withinCPUs mirrors Docker: the value must be a whole number of nanoCPUs.
func withinCPUs(value string) bool {
	r, ok := new(big.Rat).SetString(value)
	if !ok {
		return false
	}
	nano := r.Mul(r, big.NewRat(nanoPerCPU, 1))
	return nano.IsInt() && nano.Sign() > 0 && nano.Cmp(big.NewRat(maxCPUs*nanoPerCPU, 1)) <= 0
}
