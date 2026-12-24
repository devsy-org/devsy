package up

import (
	"context"
	"errors"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestPrepareClientRejectsBadFeaturesBeforeSaving(t *testing.T) {
	resolved := false
	cmd := &UpCmd{
		GlobalFlags: &flags.GlobalFlags{},
		resolveWorkspace: func(
			context.Context, *config.Config, workspace2.ResolveParams,
		) (client2.BaseWorkspaceClient, error) {
			resolved = true
			return nil, errors.New("unexpected resolve")
		},
	}
	cmd.AdditionalFeatures = "null"

	_, err := cmd.prepareClient(context.Background(), testConfig(), nil)

	require.ErrorContains(t, err, "must be a JSON object")
	assert.False(t, resolved)
}
