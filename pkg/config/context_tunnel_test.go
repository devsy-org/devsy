package config

import (
	"testing"
)

func TestContextOptionSSHTunnelMode_Exists(t *testing.T) {
	found := false
	for _, opt := range ContextOptions {
		if opt.Name == ContextOptionSSHTunnelMode {
			found = true
			if opt.Default != BoolFalse {
				t.Errorf("expected default %q, got %q", BoolFalse, opt.Default)
			}
			if len(opt.Enum) != 2 || opt.Enum[0] != BoolTrue || opt.Enum[1] != BoolFalse {
				t.Errorf("expected enum [true, false], got %v", opt.Enum)
			}
			break
		}
	}
	if !found {
		t.Fatal("ContextOptionSSHTunnelMode not found in ContextOptions")
	}
}
