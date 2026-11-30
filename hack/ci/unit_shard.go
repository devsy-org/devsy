package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

var (
	errInvalidShard   = errors.New("invalid shard")
	errInvalidWeights = errors.New("invalid unit package weights")
)

// shardPlan says which slice of the discovered packages one job runs. The zero
// value, and a count of one, run everything.
type shardPlan struct {
	index   int
	count   int
	module  string
	base    float64
	seconds map[string]float64
}

// parseShard reads "INDEX/COUNT" with INDEX counted from one. Empty means no
// sharding.
func parseShard(value string) (shardPlan, error) {
	if value == "" {
		return shardPlan{}, nil
	}
	left, right, ok := strings.Cut(value, "/")
	index, errIndex := strconv.Atoi(left)
	count, errCount := strconv.Atoi(right)
	if !ok || errIndex != nil || errCount != nil || count < 1 || index < 1 || index > count {
		return shardPlan{}, fmt.Errorf(
			"%w: %q, want INDEX/COUNT with 1 <= INDEX <= COUNT",
			errInvalidShard, value,
		)
	}
	return shardPlan{index: index, count: count}, nil
}

func (s shardPlan) active() bool {
	return s.count > 1
}

// runsStep reports whether this shard runs step. Steps with fixed package
// lists run on the first shard only; discovered packages are split.
func (s shardPlan) runsStep(step UnitStep) bool {
	return !s.active() || step.Discover || s.index == 1
}

func (s shardPlan) weight(importPath string) float64 {
	relative := strings.TrimPrefix(importPath, s.module+"/")
	return s.base + s.seconds[relative]
}

// pick returns the packages of this shard, in their original order. It places
// the heaviest package first on the lightest shard, so every package lands on
// exactly one shard and the result does not depend on map order.
func (s shardPlan) pick(packages []string) []string {
	if !s.active() {
		return packages
	}
	order := slices.Clone(packages)
	slices.SortStableFunc(order, func(a, b string) int {
		if wa, wb := s.weight(a), s.weight(b); wa != wb {
			if wa > wb {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	loads := make([]float64, s.count)
	mine := map[string]bool{}
	for _, pkg := range order {
		lightest := 0
		for i, load := range loads {
			if load < loads[lightest] {
				lightest = i
			}
		}
		loads[lightest] += s.weight(pkg)
		if lightest == s.index-1 {
			mine[pkg] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(packages), func(pkg string) bool { return !mine[pkg] })
}

func (t UnitTier) validateWeights() error {
	if t.PackageBaseSeconds < 0 {
		return fmt.Errorf("%w: package_base_seconds is negative", errInvalidWeights)
	}
	for pkg, seconds := range t.PackageSeconds {
		if pkg == "" || seconds < 0 {
			return fmt.Errorf("%w: %q: %v", errInvalidWeights, pkg, seconds)
		}
	}
	return nil
}
