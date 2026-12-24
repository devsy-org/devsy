package redact

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/signals/redact/internal/credwords"
)

const (
	realEnvSecret = "realsecret-value-1"
	flagTrue      = "true"
)

var flagForms = []string{
	flagTrue, "TRUE", "True", "false", "FALSE", "yes", "No", "on", "On", "OFF", "off", "0", "1",
}

// credentialEnvNames reads every credential word from the shared table, so a
// new word is covered without a change here. The AUTH segment names are the
// ones the name rule adds.
func credentialEnvNames(t *testing.T) []string {
	t.Helper()
	var table struct {
		Words []string `json:"words"`
		Exact []string `json:"exact"`
	}
	if err := json.Unmarshal(credwords.Table, &table); err != nil {
		t.Fatal(err)
	}
	names := []string{"GITHUB_AUTH", "DISABLE_AUTH", "AUTH_USER"}
	for _, word := range append(table.Words, table.Exact...) {
		names = append(names, word, "DEVSY_"+word, strings.ToLower(word)+"_value")
	}
	return names
}

func TestEnvironmentFlagValuesRegisterNothing(t *testing.T) {
	t.Parallel()
	builders := map[string]func(string) *Redactor{
		"Environment": environmentRedactor,
		"FromEntries": entriesRedactor,
	}
	for _, name := range credentialEnvNames(t) {
		for builderName, build := range builders {
			for _, flag := range flagForms {
				r := build(name + "=" + flag)
				text := "x " + flag + " y " + strings.ToLower(flag)
				if got := r.Redact(text); got != text {
					t.Fatalf("%s %s=%s: Redact(%q) = %q", builderName, name, flag, text, got)
				}
			}
			r := build(name + "=" + realEnvSecret)
			if got := r.Redact("x " + realEnvSecret); strings.Contains(got, realEnvSecret) {
				t.Fatalf("%s %s: a real value was not masked: %q", builderName, name, got)
			}
		}
	}
}

func TestFlagValuesCannotReachTheOrdinaryMinimum(t *testing.T) {
	t.Parallel()
	for _, flag := range flagForms {
		if !isFlagValue(flag) || len(flag) >= minEnvBytes {
			t.Errorf(
				"%q: flag %v, %d bytes, ordinary minimum %d",
				flag,
				isFlagValue(flag),
				len(flag),
				minEnvBytes,
			)
		}
	}
	r := FromEntries([]string{"FEATURE_X=true", "RETRIES=1", "VERBOSE=off", "MODE=yes"})
	if text := "true 1 off yes"; r.Redact(text) != text {
		t.Errorf("an ordinary name registered a flag: %q", r.Redact(text))
	}
}

func TestIsFlagValueIsWholeAndExact(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{
		"": false, " true": false, "true ": false, "trueish": false, "true;x": false, "10": false,
		"2": false, "y": false, "n": false, "t": false, "enabled": false, "True": true, "YES": true,
	} {
		if got := isFlagValue(value); got != want {
			t.Errorf("isFlagValue(%q) = %v, want %v", value, got, want)
		}
	}
}
