package up

import (
	"testing"

	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

const testSnapshotImage = "ghcr.io/acme/snapshots:my-ws-20260731150405-abcxyz"

func TestEnsureArgsForFromSnapshot_SynthesizesPlaceholderWhenArgsEmpty(t *testing.T) {
	cmd := &UpCmd{}
	cmd.FromSnapshot = testSnapshotImage
	args := cmd.ensureArgsForFromSnapshot(nil)

	if len(args) != 1 || args[0] != cmd.FromSnapshot {
		t.Errorf(
			"args = %v, want a single placeholder arg "+
				"(without one, resolveWorkspace never takes its create-new-workspace path)",
			args,
		)
	}
}

func TestEnsureArgsForFromSnapshot_LeavesNonEmptyArgsUntouched(t *testing.T) {
	cmd := &UpCmd{}
	cmd.FromSnapshot = testSnapshotImage
	args := cmd.ensureArgsForFromSnapshot([]string{"already-set"})

	if len(args) != 1 || args[0] != "already-set" {
		t.Errorf("args = %v, want unchanged [already-set]", args)
	}
}

func TestEnsureArgsForFromSnapshot_NoOpWithoutFromSnapshot(t *testing.T) {
	cmd := &UpCmd{}

	args := cmd.ensureArgsForFromSnapshot(nil)

	if args != nil {
		t.Errorf("args = %v, want nil (no --from-snapshot, nothing to synthesize)", args)
	}
}

func TestEnsureArgs_SynthesizesPlaceholderWhenSourceProvidedAndArgsEmpty(t *testing.T) {
	cmd := &UpCmd{}
	cmd.Source = "https://github.com/devsy-org/devsy"

	args := cmd.ensureArgs(nil)

	if len(args) != 1 || args[0] != cmd.Source {
		t.Errorf(
			"args = %v, want a single placeholder arg [https://github.com/devsy-org/devsy]",
			args,
		)
	}
}

func TestEnsureArgs_PrefersFromSnapshotOverSourceWhenBothEmptyArgs(t *testing.T) {
	cmd := &UpCmd{}
	cmd.FromSnapshot = testSnapshotImage
	cmd.Source = "https://github.com/devsy-org/devsy"
	args := cmd.ensureArgs(nil)

	if len(args) != 1 || args[0] != cmd.FromSnapshot {
		t.Errorf("args = %v, want snapshot arg", args)
	}
}

func TestRestoreFeatures(t *testing.T) {
	saved := &provider2.Workspace{DevContainerFeatures: `{"saved":{}}`}

	cmd := &UpCmd{}
	cmd.restoreFeatures(saved)
	assert.Equal(t, saved.DevContainerFeatures, cmd.AdditionalFeatures)

	cmd = &UpCmd{}
	cmd.AdditionalFeatures = `{"flag":{}}`
	cmd.restoreFeatures(saved)
	assert.Equal(t, `{"flag":{}}`, cmd.AdditionalFeatures)
}

func TestCheckFeatures(t *testing.T) {
	assert.NoError(t, checkFeatures(""))
	assert.NoError(t, checkFeatures(`{"ghcr.io/x/a:1":{}}`))
	assert.Error(t, checkFeatures("{"))
	assert.Error(t, checkFeatures("null"))
	assert.Error(t, checkFeatures(`["ghcr.io/x/a:1"]`))
}
