package git

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testGitPromptEnv = "GIT_TERMINAL_PROMPT=0"
	testGitKey0Entry = "GIT_CONFIG_KEY_0=test.first"
	testGitKey1Entry = "GIT_CONFIG_KEY_1=test.second"
	testGitCount2    = "GIT_CONFIG_COUNT=2"
	testGitKey5      = "GIT_CONFIG_KEY_5=a"
	testGitKey2      = "GIT_CONFIG_KEY_2=b"
)

func TestAppendGitConfig_PreserveInheritedEntries(t *testing.T) {
	environ := []string{
		testGitCount2,
		testGitKey0Entry,
		"GIT_CONFIG_VALUE_0=first",
		testGitKey1Entry,
		"GIT_CONFIG_VALUE_1=second",
	}
	baseEnv := []string{testGitPromptEnv}

	result := AppendGitConfigWithEnviron(
		baseEnv,
		environ,
		"http.https://github.com/.extraHeader",
		"secret-token",
	)

	// Verify base environment preserved
	assert.Contains(t, result, "GIT_TERMINAL_PROMPT=0")

	// Verify appended config entries
	assert.Contains(t, result, "GIT_CONFIG_COUNT=3")
	assert.Contains(t, result, "GIT_CONFIG_KEY_2=http.https://github.com/.extraHeader")
	assert.Contains(t, result, "GIT_CONFIG_VALUE_2=secret-token")

	// Verify effective merged environment seen by a child process
	merged := append(append([]string(nil), environ...), result...)
	assert.Equal(t, "3", envValue(merged, "GIT_CONFIG_COUNT"))
	assert.Equal(t, "test.first", envValue(merged, "GIT_CONFIG_KEY_0"))
	assert.Equal(t, "first", envValue(merged, "GIT_CONFIG_VALUE_0"))
	assert.Equal(t, "test.second", envValue(merged, "GIT_CONFIG_KEY_1"))
	assert.Equal(t, "second", envValue(merged, "GIT_CONFIG_VALUE_1"))
	assert.Equal(t, "http.https://github.com/.extraHeader", envValue(merged, "GIT_CONFIG_KEY_2"))
	assert.Equal(t, "secret-token", envValue(merged, "GIT_CONFIG_VALUE_2"))
}

func TestAppendGitConfig_NoInheritedEntries(t *testing.T) {
	baseEnv := []string{testGitPromptEnv}

	result := AppendGitConfigWithEnviron(
		baseEnv,
		nil,
		"http.https://github.com/.extraHeader",
		"secret-token",
	)

	assert.Contains(t, result, "GIT_TERMINAL_PROMPT=0")
	assert.Contains(t, result, "GIT_CONFIG_COUNT=1")
	assert.Contains(t, result, "GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader")
	assert.Contains(t, result, "GIT_CONFIG_VALUE_0=secret-token")
}

func TestAppendGitConfig_SparseInheritedKey(t *testing.T) {
	result := AppendGitConfigWithEnviron(nil, []string{testGitKey5}, "k", "v")

	assert.Contains(t, result, "GIT_CONFIG_COUNT=7")
	assert.Contains(t, result, "GIT_CONFIG_KEY_6=k")
	assert.Contains(t, result, "GIT_CONFIG_VALUE_6=v")
}

func TestNextGitConfigIndex(t *testing.T) {
	tests := []struct {
		name    string
		baseEnv []string
		environ []string
		want    int
	}{
		{"descending keys", nil, []string{testGitKey5, testGitKey2}, 6},
		{"larger environ key", []string{testGitKey2}, []string{testGitKey5}, 6},
		{"larger base key", []string{testGitKey5}, []string{testGitKey2}, 6},
		{"missing equal", nil, []string{"GIT_CONFIG_KEY_9"}, 0},
		{
			"missing equal with valid key",
			nil,
			[]string{"GIT_CONFIG_KEY_9", "GIT_CONFIG_KEY_1=a"},
			2,
		},
		{"nonnumeric index", nil, []string{"GIT_CONFIG_KEY_x=a"}, 0},
		{"empty index", nil, []string{"GIT_CONFIG_KEY_=a"}, 0},
		{"partially numeric index", nil, []string{"GIT_CONFIG_KEY_1x=a"}, 0},
		{"negative index", nil, []string{"GIT_CONFIG_KEY_-3=a"}, 0},
		{"sparse key", nil, []string{testGitKey5}, 6},
		{"lone key zero", nil, []string{"GIT_CONFIG_KEY_0=x"}, 1},
		{"lone base key zero", []string{"GIT_CONFIG_KEY_0=x"}, nil, 1},
		{"plus sign index", nil, []string{"GIT_CONFIG_KEY_+3=a"}, 4},
		{"leading zeros index", nil, []string{"GIT_CONFIG_KEY_007=a"}, 8},
		{"overflowing index", nil, []string{"GIT_CONFIG_KEY_99999999999999999999=a"}, 0},
		{"count exceeds key", []string{"GIT_CONFIG_COUNT=10", "GIT_CONFIG_KEY_3=a"}, nil, 10},
		{"key exceeds count", []string{testGitCount2, testGitKey5}, nil, 6},
		{"count with first key", []string{"GIT_CONFIG_COUNT=3", "GIT_CONFIG_KEY_0=a"}, nil, 3},
		{"equal in value", nil, []string{"GIT_CONFIG_KEY_4=a=b"}, 5},
		{"different prefixes", nil, []string{"GIT_CONFIG_VALUE_7=x", "XGIT_CONFIG_KEY_7=x"}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, nextGitConfigIndex(tt.baseEnv, tt.environ))
		})
	}
}

func TestAppendGitConfig_MalformedInheritedCount(t *testing.T) {
	for _, badCount := range []string{"bogus", "-1", "invalid"} {
		t.Run(badCount, func(t *testing.T) {
			environ := []string{
				"GIT_CONFIG_COUNT=" + badCount,
				testGitKey0Entry,
				"GIT_CONFIG_VALUE_0=first",
				testGitKey1Entry,
				"GIT_CONFIG_VALUE_1=second",
			}
			baseEnv := []string{testGitPromptEnv}

			result := AppendGitConfigWithEnviron(
				baseEnv,
				environ,
				"http.https://github.com/.extraHeader",
				"secret-token",
			)

			// Even with malformed count, existing keys 0 and 1 are detected and key 2 is appended
			assert.Contains(t, result, "GIT_CONFIG_COUNT=3")
			assert.Contains(t, result, "GIT_CONFIG_KEY_2=http.https://github.com/.extraHeader")
			assert.Contains(t, result, "GIT_CONFIG_VALUE_2=secret-token")
		})
	}
}

func TestAppendGitConfig_BaseEnvAlreadyHasCount(t *testing.T) {
	baseEnv := []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=test.initial",
		"GIT_CONFIG_VALUE_0=initial",
	}

	result := AppendGitConfigWithEnviron(
		baseEnv,
		nil,
		"http.https://github.com/.extraHeader",
		"secret-token",
	)

	// Previous GIT_CONFIG_COUNT=1 in baseEnv must be replaced by GIT_CONFIG_COUNT=2
	countMatches := 0
	for _, entry := range result {
		if strings.HasPrefix(entry, "GIT_CONFIG_COUNT=") {
			countMatches++
		}
	}
	assert.Equal(t, 1, countMatches)
	assert.Contains(t, result, "GIT_CONFIG_COUNT=2")
	assert.Contains(t, result, "GIT_CONFIG_KEY_0=test.initial")
	assert.Contains(t, result, "GIT_CONFIG_KEY_1=http.https://github.com/.extraHeader")
	assert.Contains(t, result, "GIT_CONFIG_VALUE_1=secret-token")
}

func TestAppendGitConfig_GitObservesAllEntries(t *testing.T) {
	environ := []string{
		testGitCount2,
		testGitKey0Entry,
		"GIT_CONFIG_VALUE_0=first-value",
		testGitKey1Entry,
		"GIT_CONFIG_VALUE_1=second-value",
	}
	baseEnv := []string{testGitPromptEnv}

	extra := AppendGitConfigWithEnviron(baseEnv, environ, "test.third", "third-value")
	merged := append(append([]string(nil), environ...), extra...)

	// Execute real git command to confirm git observes all three values via its environment
	runGitConfig := func(key string) string {
		cmd := exec.CommandContext(
			context.Background(),
			"git",
			"config",
			"--get",
			key,
		) // #nosec G204
		cmd.Env = merged
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "reading config %s: %s", key, string(out))
		return strings.TrimSpace(string(out))
	}

	assert.Equal(t, "first-value", runGitConfig("test.first"))
	assert.Equal(t, "second-value", runGitConfig("test.second"))
	assert.Equal(t, "third-value", runGitConfig("test.third"))
}

func envValue(env []string, key string) string {
	prefix := key + "="
	last := ""
	for _, entry := range env {
		if val, ok := strings.CutPrefix(entry, prefix); ok {
			last = val
		}
	}
	return last
}
