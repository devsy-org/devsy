package workspace

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	commitSaveCall    = "saveManifest"
	commitConfigCall  = "updateConfig"
	commitRestoreCall = "restoreManifest"
	commitPrimaryText = "primary failure"
)

var (
	errCommitPrimary = errors.New(commitPrimaryText)
	errCommitRestore = errors.New("restore failure")
)

type commitFlagCase struct {
	name                                      string
	replace, had                              bool
	failCall, restoreFailCall                 string
	calls                                     []string
	errorText                                 string
	primary, restore                          bool
	backupMoved, installed, committed, retain bool
}

func commitFlagOps(t *testing.T, tc commitFlagCase, calls *[]string) providerUpdateCommitOps {
	t.Helper()
	record := func(call string) error {
		*calls = append(*calls, call)
		if call == tc.failCall {
			return errCommitPrimary
		}
		if call == tc.restoreFailCall {
			return errCommitRestore
		}
		return nil
	}
	return providerUpdateCommitOps{
		rename: func(from, to string) error {
			return record("rename " + filepath.ToSlash(from) + " -> " + filepath.ToSlash(to))
		},
		saveManifest: func(context string, replacement *provider.ProviderConfig) error {
			assert.Equal(t, "commit-test-context", context)
			assert.Equal(t, "provider", replacement.Name)
			return record(commitSaveCall)
		},
		updateConfig: func(context, path string, update func(*config.Config) error) error {
			assert.Equal(t, "commit-test-context", context)
			assert.Empty(t, path)
			assert.NotNil(t, update)
			return record(commitConfigCall)
		},
		restoreManifest: func(path string, content []byte, mode fs.FileMode) error {
			assert.Equal(t, "manifest", path)
			assert.Equal(t, []byte("old"), content)
			assert.Equal(t, fs.FileMode(0o640), mode)
			return record(commitRestoreCall)
		},
		removeStage: func(path string) error { return record("removeStage " + path) },
	}
}

func runCommitFlagCase(t *testing.T, tc commitFlagCase) {
	t.Helper()
	p := &preparedProviderReplacement{
		live:            "live",
		stage:           "stage",
		manifest:        "manifest",
		oldManifest:     []byte("old"),
		oldMode:         0o640,
		replaceBinaries: tc.replace,
		hadBinaries:     tc.had,
	}
	var calls []string
	err := p.commit(
		ProviderParams{DevsyConfig: &config.Config{DefaultContext: "commit-test-context"}},
		&provider.ProviderConfig{Name: "provider"},
		commitFlagOps(t, tc, &calls),
	)
	if tc.primary {
		require.ErrorIs(t, err, errCommitPrimary)
	} else {
		require.NoError(t, err)
	}
	if tc.restore {
		require.ErrorIs(t, err, errCommitRestore)
	}
	if tc.errorText != "" {
		assert.EqualError(t, err, tc.errorText)
	}
	assert.Equal(t, tc.calls, calls)
	assert.Equal(t, tc.backupMoved, p.backupMoved)
	assert.Equal(t, tc.installed, p.installed)
	assert.Equal(t, tc.committed, p.committed)
	assert.Equal(t, tc.retain, p.retain)
}

const (
	commitBackupCall        = "rename live -> stage/backup"
	commitPromoteCall       = "rename stage/binaries -> live"
	commitFailedNewCall     = "rename live -> stage/failed-new"
	commitRestoreBackupCall = "rename stage/backup -> live"
)

func commitSuccessCases() []commitFlagCase {
	return []commitFlagCase{
		{name: "manifest only", calls: []string{commitSaveCall, commitConfigCall}, committed: true},
		{
			name:      "config fails without binaries",
			failCall:  commitConfigCall,
			calls:     []string{commitSaveCall, commitConfigCall, commitRestoreCall},
			primary:   true,
			errorText: commitPrimaryText,
		},
		{
			name:    "replace existing",
			replace: true,
			had:     true,
			calls: []string{
				commitBackupCall,
				commitPromoteCall,
				commitSaveCall,
				commitConfigCall,
			},
			backupMoved: true,
			installed:   true,
			committed:   true,
		},
		{
			name:      "install without backup",
			replace:   true,
			calls:     []string{commitPromoteCall, commitSaveCall, commitConfigCall},
			installed: true,
			committed: true,
		},
	}
}

func commitFailureCases() []commitFlagCase {
	return []commitFlagCase{
		{
			name:      "backup fails",
			replace:   true,
			had:       true,
			failCall:  commitBackupCall,
			calls:     []string{commitBackupCall},
			primary:   true,
			errorText: "backup old provider binaries: primary failure",
		},
		{
			name:      "promote fails",
			replace:   true,
			had:       true,
			failCall:  commitPromoteCall,
			calls:     []string{commitBackupCall, commitPromoteCall, commitRestoreBackupCall},
			primary:   true,
			errorText: "promote provider binaries: primary failure",
		},
		{
			name:            "promote and restore fail",
			replace:         true,
			had:             true,
			failCall:        commitPromoteCall,
			restoreFailCall: commitRestoreBackupCall,
			calls:           []string{commitBackupCall, commitPromoteCall, commitRestoreBackupCall},
			primary:         true,
			restore:         true,
			errorText:       "promote provider binaries: primary failure\nrestore provider binary backup: restore failure",
			backupMoved:     true,
			retain:          true,
		},
		{
			name:      "promote fails without backup",
			replace:   true,
			failCall:  commitPromoteCall,
			calls:     []string{commitPromoteCall},
			primary:   true,
			errorText: "promote provider binaries: primary failure",
		},
	}
}

func commitRecoveryCases() []commitFlagCase {
	return []commitFlagCase{
		{
			name:     "manifest fails",
			replace:  true,
			had:      true,
			failCall: commitSaveCall,
			calls: []string{
				commitBackupCall,
				commitPromoteCall,
				commitSaveCall,
				commitRestoreCall,
				commitFailedNewCall,
				commitRestoreBackupCall,
			},
			primary:   true,
			errorText: commitPrimaryText,
		},
		{
			name:     "config fails",
			replace:  true,
			had:      true,
			failCall: commitConfigCall,
			calls: []string{
				commitBackupCall,
				commitPromoteCall,
				commitSaveCall,
				commitConfigCall,
				commitRestoreCall,
				commitFailedNewCall,
				commitRestoreBackupCall,
			},
			primary:   true,
			errorText: commitPrimaryText,
		},

		{
			name:            "manifest restoration fails",
			replace:         true,
			had:             true,
			failCall:        commitSaveCall,
			restoreFailCall: commitRestoreCall,
			calls: []string{
				commitBackupCall,
				commitPromoteCall,
				commitSaveCall,
				commitRestoreCall,
				commitFailedNewCall,
				commitRestoreBackupCall,
			},
			primary:   true,
			restore:   true,
			errorText: "primary failure\nrestore failure",
			retain:    true,
		},
	}
}

func TestPreparedProviderCommitFlags(t *testing.T) {
	cases := append(commitSuccessCases(), commitFailureCases()...)
	cases = append(cases, commitRecoveryCases()...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runCommitFlagCase(t, tc) })
	}
}
