package redact

import (
	"strings"
	"testing"
)

func TestMemberMaskerKeyLimitOnTheMaskerItself(t *testing.T) {
	t.Parallel()
	for _, size := range []int{63, 64} {
		key := "password" + strings.Repeat("x", size-len("password"))
		masker := memberMasker{mask: (&Redactor{}).jsonMask()}
		got := masker.write("{\""+key+"\":\"fake-canary\"}") + masker.flush()
		if got != "{\""+key+"\":\"***\"}" {
			t.Errorf("%d byte key: %q", size, got)
		}
	}
}

func TestMemberMaskerKeyOverTheLimitIsNotACandidate(t *testing.T) {
	t.Parallel()
	key := "password" + strings.Repeat("x", maxMemberKey+1-len("password"))
	var masker memberMasker
	masker.mask = (&Redactor{}).jsonMask()
	input := "{\"" + key + "\":\"public-value\"}"
	if got := masker.write(input) + masker.flush(); got != input {
		t.Fatalf("a %d byte key was treated as a member: %q", maxMemberKey+1, got)
	}
}
