package redact

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"testing"
)

func TestValueJSONBytesPEMPublicParity(t *testing.T) {
	t.Parallel()
	const first = `"a":"-----BEGIN PRIVATE KEY-----","-----END PRIVATE KEY----- first":"first kept"`
	second := strings.Join(
		[]string{`"b":"-----BEGIN `, `-----","-----END `, `----- second":"second kept"`},
		"RSA PRIVATE KEY",
	)
	forward, reverse := first+","+second, second+","+first
	tests := []struct {
		name, members string
		natural       bool
	}{
		{name: "forward", members: forward},
		{name: "reverse", members: reverse},
		{name: "natural-forward", members: forward, natural: true},
		{name: "natural-reverse", members: reverse, natural: true},
	}
	r := New(Options{})
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			assertPEMPublicParity(t, r, test.members, test.natural)
		})
	}
}

func assertPEMPublicParity(t *testing.T, r *Redactor, members string, natural bool) {
	t.Helper()
	const naturalValue = "natural-name"
	if natural {
		members = `"***":"` + naturalValue + `",` + members
	}
	input := `{` + members + `,"tail":"tail kept"}`
	public := r.Redact(input)
	private := encodeCompositeValue(t, r.redactValue([]byte(input)))
	if !natural {
		if private != public {
			t.Error("private output differs from public output without a natural mask key")
		}
		return
	}
	assertPEMNaturalMember(
		t,
		decodePEMTestObject(t, public),
		decodePEMTestObject(t, private),
		naturalValue,
	)
}

func assertPEMNaturalMember(t *testing.T, want, got map[string]string, naturalValue string) {
	t.Helper()
	if mismatch := pemNaturalMemberMismatch(want, got, naturalValue); mismatch != "" {
		t.Error(mismatch)
	}
}

func pemNaturalMemberMismatch(want, got map[string]string, naturalValue string) string {
	if got[defaultMask] != naturalValue {
		return "private output did not retain the original member"
	}
	private := maps.Clone(got)
	delete(private, defaultMask)
	if key, mismatch := mismatchedPEMOrdinaryKey(want, private); mismatch {
		return fmt.Sprintf("private output did not preserve public member %q", key)
	}
	if key, mismatch := mismatchedPEMOrdinaryKey(private, want); mismatch {
		return fmt.Sprintf("private output added ordinary member %q", key)
	}
	if !maps.Equal(pemTestAliasValues(private), pemTestAliasValues(want)) {
		return "private and public output have different generated members"
	}
	return ""
}

func mismatchedPEMOrdinaryKey(want, got map[string]string) (string, bool) {
	for key, value := range want {
		actual, ok := got[key]
		if !isPEMTestAlias(key) && (!ok || actual != value) {
			return key, true
		}
	}
	return "", false
}

func TestPEMNaturallyNamedMemberRejectsRenamedRedactedValue(t *testing.T) {
	t.Parallel()
	const naturalValue = "natural-name"
	want := map[string]string{defaultMask: "second kept", "a": defaultMask, "b": defaultMask}
	got := map[string]string{
		defaultMask:        naturalValue,
		defaultMask + "_1": "second kept",
		"a":                defaultMask,
		"b":                defaultMask,
	}
	if mismatch := pemNaturalMemberMismatch(want, got, naturalValue); mismatch != "" {
		t.Fatal(mismatch)
	}
	got[defaultMask+"_2"] = got["a"]
	delete(got, "a")
	if mismatch := pemNaturalMemberMismatch(
		want,
		got,
		naturalValue,
	); mismatch != `private output did not preserve public member "a"` {
		t.Fatalf("renamed public member: unexpected comparison result %q", mismatch)
	}
}

func TestPEMParityRejectsPrivateOnlyMembers(t *testing.T) {
	t.Parallel()
	const natural = "original"
	public := map[string]string{"a": defaultMask, defaultMask: "visible"}
	for _, key := range []string{"unexpected", defaultMask + "_01"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			private := map[string]string{
				"a":                defaultMask,
				defaultMask:        natural,
				defaultMask + "_1": "visible",
			}
			if mismatch := pemNaturalMemberMismatch(public, private, natural); mismatch != "" {
				t.Fatal(mismatch)
			}
			private[key] = "extra"
			mismatch := pemNaturalMemberMismatch(public, private, natural)
			if mismatch != fmt.Sprintf("private output added ordinary member %q", key) {
				t.Errorf("extra private member %q: unexpected comparison result %q", key, mismatch)
			}
		})
	}
}

func pemTestAliasValues(out map[string]string) map[string]int {
	counts := make(map[string]int)
	for key, value := range out {
		if isPEMTestAlias(key) {
			counts[value]++
		}
	}
	return counts
}

func isPEMTestAlias(key string) bool {
	if key == defaultMask {
		return true
	}
	suffix, ok := strings.CutPrefix(key, defaultMask+"_")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(suffix)
	return err == nil && n > 0 && strconv.Itoa(n) == suffix
}

func TestValueJSONBytesPEMNestedCutoffs(t *testing.T) {
	t.Parallel()
	const original = `"***":"preceding duplicate","\u002a**":"inner last","***_1":"inner suffix"`
	const masked = `"a":"-----BEGIN PRIVATE KEY-----","b":"fixture","c":"-----END PRIVATE KEY-----"`
	const outer = `{"***":"outer natural","***_2":"outer suffix","child":`
	r := New(Options{})
	want := map[string]any{
		defaultMask:        "outer natural",
		defaultMask + "_2": "outer suffix",
		"child": map[string]string{
			defaultMask:        "inner last",
			defaultMask + "_1": "inner suffix",
			defaultMask + "_2": defaultMask,
			"a":                defaultMask,
		},
		"leaf": "",
	}
	base := len(encodeCompositeValue(t, want))
	for _, delta := range []int{-1, 0, 1} {
		size := maxValueBytes + delta - base
		leaf := strings.Repeat("<", size/6) + strings.Repeat("x", size%6)
		want["leaf"] = leaf
		for _, members := range []string{original + "," + masked, masked + "," + original} {
			input := []byte(outer + `{` + members + `},"leaf":"` + leaf + `"}`)
			assertCompositeMarshalBoundary(
				t,
				r,
				marshalBoundary{input: input, want: want, delta: delta},
			)
		}
	}
}

func TestValueJSONBytesPEMDuplicateOriginalLastWins(t *testing.T) {
	t.Parallel()
	const first = `"a":"-----BEGIN PRIVATE KEY-----","-----END PRIVATE KEY----- repeat":"previous value"`
	const second = `"b":"-----BEGIN PRIVATE KEY-----","-----END PRIVATE KEY----- repeat":"current value"`
	r := New(Options{})
	wire := encodeCompositeValue(t, r.redactValue([]byte("{"+first+","+second+"}")))
	out := decodePEMTestObject(t, wire)
	if !containsPEMTestValue(out, "current value") || containsPEMTestValue(out, "previous value") {
		t.Error("duplicate original key did not retain only its last value")
	}
}

func decodePEMTestObject(t *testing.T, wire string) map[string]string {
	t.Helper()
	var out map[string]string
	if err := json.Unmarshal([]byte(wire), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func containsPEMTestValue(out map[string]string, value string) bool {
	for entry := range maps.Values(out) {
		if entry == value {
			return true
		}
	}
	return false
}
