package redact

import (
	"strings"
	"testing"
)

const flagCanary = "hunter2-flag-canary-9"

// longPlainLine is a line over 64 KiB with no : or = in it, which the
// diagnostic entry points read with the cheap plain path.
func longPlainLine(head, tail string) string {
	return head + strings.Repeat("x", streamLineLimit) + tail
}

func flagCueInputs() map[string]string {
	return map[string]string{
		"password flag":     longPlainLine("", " --password "+flagCanary+" tail"),
		"pwd flag":          longPlainLine("", " --pwd "+flagCanary),
		"pass flag":         longPlainLine("", " --pass "+flagCanary),
		"secret set":        longPlainLine("", " secret set X --value "+flagCanary),
		"api key flag":      longPlainLine("", " --api-key "+flagCanary),
		"flag before 64KiB": longPlainLine("run --password "+flagCanary+" ", " tail"),
		"long key": longPlainLine(
			"",
			" --"+strings.Repeat("a", 90)+"-password "+flagCanary,
		),
	}
}

// flagBoundary reports a cut within two bytes of the canary or next to a space.
func flagBoundary(input string, cut int) bool {
	canary := strings.LastIndex(input, flagCanary)
	edge := canary >= 0 && cut >= canary-2 && cut <= canary+len(flagCanary)+2
	return edge || input[cut-1] == ' ' || input[cut] == ' '
}

// flagCutsEvery splits input in chunks of 4093 and at every step-th byte of its
// last 40 bytes. A boundary cut stays at any step, so every cut next to a flag
// word or its value is tried.
func flagCutsEvery(input string, step int) [][]string {
	plans := [][]string{{input}, urlChunks(input, 4093)}
	start := max(1, len(input)-40)
	for cut := start; cut < len(input); cut++ {
		if (cut-start)%step == 0 || flagBoundary(input, cut) {
			plans = append(plans, []string{input[:cut], input[cut:]})
		}
	}
	return plans
}

func missingFlagCut(input string, step int) int {
	seen := map[int]bool{}
	for _, plan := range flagCutsEvery(input, step) {
		if len(plan) == 2 {
			seen[len(plan[0])] = true
		}
	}
	for cut := max(1, len(input)-40); cut < len(input); cut++ {
		if flagBoundary(input, cut) && !seen[cut] {
			return cut
		}
	}
	return 0
}

// A sampled sweep keeps every cut next to a flag word, its space and its value.
func TestFlagCutsKeepEveryBoundaryAtAnyStep(t *testing.T) {
	t.Parallel()
	for name, input := range flagCueInputs() {
		for _, step := range []int{1, 4, 7, 40} {
			if cut := missingFlagCut(input, step); cut != 0 {
				t.Fatalf("%s: step %d drops the cut at %d", name, step, cut)
			}
		}
	}
}
