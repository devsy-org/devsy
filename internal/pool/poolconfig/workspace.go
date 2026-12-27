package poolconfig

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/docker/go-units"
)

const workspaceLimitPrefix = "spec.workspace.limits."

const (
	minMemoryBytes = 6 << 20
	minNanoCPUs    = spawnpolicy.NanoPerCPU / 100
)

// Start with bounded headroom for an agent and its build tools.
const (
	defaultMemoryBytes = 4 << 30
	defaultPids        = 1024
	defaultNanoCPUs    = 2 * spawnpolicy.NanoPerCPU
)

type Workspace struct {
	Limits WorkspaceLimits `json:"limits,omitzero"`
}

// WorkspaceLimits holds operator-owned settings; omitted fields use the pool defaults.
type WorkspaceLimits struct {
	Memory *string      `json:"memory,omitempty"` // Docker binary size string, e.g. 4g.
	Pids   *int64       `json:"pids,omitempty"`   // Maximum number of processes and threads.
	CPUs   *json.Number `json:"cpus,omitempty"`   // Decimal CPU count, e.g. 1.5.
}

// InvalidWorkspaceLimitError identifies an invalid field without exposing its value.
type InvalidWorkspaceLimitError struct {
	Field string
	line  int
}

func (e InvalidWorkspaceLimitError) Error() string {
	if e.line > 0 {
		return fmt.Sprintf("%s (line %d): invalid workspace limit", e.Field, e.line)
	}
	return e.Field + ": invalid workspace limit"
}

type ResourceLimits struct {
	MemoryBytes int64
	Pids        int64
	NanoCPUs    int64
}

func (l ResourceLimits) WithDefaults() ResourceLimits {
	return ResourceLimits{
		MemoryBytes: cmp.Or(l.MemoryBytes, defaultMemoryBytes),
		Pids:        cmp.Or(l.Pids, defaultPids),
		NanoCPUs:    cmp.Or(l.NanoCPUs, defaultNanoCPUs),
	}
}

func (l ResourceLimits) Valid() bool {
	return validMemoryBytes(l.MemoryBytes) && validPids(l.Pids) && validNanoCPUs(l.NanoCPUs)
}

func validMemoryBytes(n int64) bool {
	return n >= minMemoryBytes && n <= spawnpolicy.MaxMemoryBytes
}

func validPids(n int64) bool {
	return n > 0 && n <= spawnpolicy.MaxPids
}

func validNanoCPUs(n int64) bool {
	return n >= minNanoCPUs && n <= spawnpolicy.MaxNanoCPUs
}

func (l ResourceLimits) CPUString() string {
	return strconv.FormatFloat(float64(l.NanoCPUs)/spawnpolicy.NanoPerCPU, 'f', -1, 64)
}

func (l ResourceLimits) canonicalSettings() WorkspaceLimits {
	return WorkspaceLimits{
		Memory: new(strconv.FormatInt(l.MemoryBytes, 10) + "b"),
		Pids:   &l.Pids,
		CPUs:   new(json.Number(l.CPUString())),
	}
}

// LimitsFrom resolves the operator's limits and fills omitted fields.
func LimitsFrom(w WorkspaceLimits) (ResourceLimits, error) {
	return resolveLimits(w, nil)
}

func resolveLimits(w WorkspaceLimits, lines map[string]int) (ResourceLimits, error) {
	l := (ResourceLimits{}).WithDefaults()
	var errs []error
	add := func(name string) {
		field := workspaceLimitPrefix + name
		errs = append(errs, InvalidWorkspaceLimitError{field, lines[field]})
	}
	if w.Memory != nil {
		n, err := units.RAMInBytes(*w.Memory)
		if err != nil || !validMemoryBytes(n) {
			add("memory")
		}
		l.MemoryBytes = n
	}
	if w.Pids != nil {
		l.Pids = *w.Pids
		if !validPids(l.Pids) {
			add("pids")
		}
	}
	if w.CPUs != nil {
		l.NanoCPUs = parseWorkspaceCPUs(*w.CPUs)
		if !validNanoCPUs(l.NanoCPUs) {
			add("cpus")
		}
	}
	return l, errors.Join(errs...)
}

func parseWorkspaceCPUs(cpus json.Number) int64 {
	if !cpuDecimal.MatchString(cpus.String()) {
		return 0
	}
	return spawnpolicy.ParseNanoCPUs(cpus.String())
}
