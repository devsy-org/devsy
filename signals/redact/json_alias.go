package redact

import "strconv"

// unusedKeyWithin charges the suffix of each candidate before it is built, and
// stops with false when the charge fails, so an alias of a long key is never
// built once the budget is spent.
func unusedKeyWithin(
	key string, reserved map[string]bool, lastAlias map[string]int, charge func(int) bool,
) (string, bool) {
	candidate, number, ok := findKeyAlias(key, lastAlias[key], func(_ int, size int) bool {
		return charge(size)
	}, func(candidate string) bool { return !reserved[candidate] })
	if ok {
		reserved[candidate] = true
		lastAlias[key] = number
	}
	return candidate, ok
}

func findKeyAlias(
	key string,
	last int,
	within func(int, int) bool,
	available func(string) bool,
) (string, int, bool) {
	for number := last + 1; ; number++ {
		suffix := "_" + strconv.Itoa(number)
		if !within(number, len(suffix)) {
			return "", number - 1, false
		}
		candidate := key + suffix
		if available(candidate) {
			return candidate, number, true
		}
	}
}
