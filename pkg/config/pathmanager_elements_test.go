package config

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

const testContext = "ctx"

var unsafeElements = []string{"..", ".", "../x", "a/b", `a\b`, "../../x", "x/.."}

func TestPathManagerRejectsIDsThatAreNotSinglePathElements(t *testing.T) {
	pm := NewReadOnlyPathManagerForHome(t.TempDir())

	builders := map[string]func(id string) (string, error){
		"workspace dir":         func(id string) (string, error) { return pm.WorkspaceDir(testContext, id) },
		"workspace agent dir":   func(id string) (string, error) { return pm.WorkspaceAgentDir(testContext, id) },
		"workspace log dir":     func(id string) (string, error) { return pm.WorkspaceLogDir(testContext, id) },
		"workspace content dir": func(id string) (string, error) { return pm.WorkspaceContentDir(testContext, id) },
		"machine dir":           func(id string) (string, error) { return pm.MachineDir(testContext, id) },
		"provider dir":          func(id string) (string, error) { return pm.ProviderDir(testContext, id) },
		"provider binaries dir": func(id string) (string, error) { return pm.ProviderBinariesDir(testContext, id) },
		"context dir":           pm.ContextDir,
	}

	for name, build := range builders {
		for _, id := range unsafeElements {
			got, err := build(id)
			if err == nil {
				t.Errorf("%s(%q) = %q, want an error", name, id, got)
			} else if !errors.Is(err, ErrInvalidPathElement) {
				t.Errorf("%s(%q) error = %v, want ErrInvalidPathElement", name, id, err)
			}
		}
	}

	if got, err := pm.ProcessPIDFile("../x"); err == nil {
		t.Errorf(`ProcessPIDFile("../x") = %q, want an error`, got)
	}
}

func TestPathManagerKeepsOrdinaryIDsUnderTheContext(t *testing.T) {
	pm := NewReadOnlyPathManagerForHome(t.TempDir())
	contextDir, err := pm.ContextDir(testContext)
	if err != nil {
		t.Fatal(err)
	}

	got, err := pm.WorkspaceDir(testContext, "my-workspace.v2")
	if err != nil {
		t.Fatalf("WorkspaceDir with an ordinary ID: %v", err)
	}
	if want := filepath.Join(contextDir, "workspaces", "my-workspace.v2"); got != want {
		t.Errorf("WorkspaceDir = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, contextDir+string(filepath.Separator)) {
		t.Errorf("WorkspaceDir %q is outside %q", got, contextDir)
	}
}

func TestValidatePathElement(t *testing.T) {
	for _, ok := range []string{"", "my-ws", "a.b", "..hidden", "name..", "ws_1"} {
		if err := ValidatePathElement(ok); err != nil {
			t.Errorf("ValidatePathElement(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range unsafeElements {
		if err := ValidatePathElement(bad); !errors.Is(err, ErrInvalidPathElement) {
			t.Errorf("ValidatePathElement(%q) = %v, want ErrInvalidPathElement", bad, err)
		}
	}
}
