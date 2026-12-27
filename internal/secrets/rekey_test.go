package secrets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/stretchr/testify/require"
)

const (
	testRekeyBackendKey     = testContext + "/" + testResolverToken
	testRekeyProtectedValue = "protected-value"
	testRekeyCommittedPhase = "committed"
)

func testProtectionManager(t *testing.T, dir, passphrase string) *ProtectionManager {
	t.Helper()
	p := NewProtectionManager(dir, DefaultUnlockResolver{ExplicitPassphrase: passphrase})
	useFastPassphraseTargets(t, p)
	p.readRemembered = func() (string, error) { return "", nil }
	p.forgetRemembered = func() error { return nil }
	return p
}

func TestRekeyCrashRecovery(t *testing.T) {
	for _, phase := range []string{
		"encrypted", "journal", "swapped", "metadata", "verified", testRekeyCommittedPhase, "cleanup",
	} {
		t.Run(phase, func(t *testing.T) {
			oldPassphrase := "old-long-test-passphrase"
			newPassphrase := "new-long-test-passphrase"
			p := testPassphraseProtectionFixture(t, oldPassphrase)
			dir := p.dir
			path := filepath.Join(dir, EncryptedFileName)
			before, err := os.ReadFile(path) // #nosec G304 -- fixed fixture in temporary directory.
			require.NoError(t, err)
			requireRekeyCrashAt(t, p, phase, newPassphrase)
			requireJournalOmits(t, dir, oldPassphrase, newPassphrase, testRekeyProtectedValue)
			recoverRekeyTwice(t, dir)
			passphrase := oldPassphrase
			if phase == testRekeyCommittedPhase || phase == "cleanup" {
				passphrase = newPassphrase
			} else {
				requireFileEquals(t, path, before, "rollback did not restore original ciphertext")
			}
			requireRecoveredSecret(t, path, passphrase)
		})
	}
}

func requireRekeyCrashAt(t *testing.T, p *ProtectionManager, phase, newPassphrase string) {
	t.Helper()
	crashed := errors.New("simulated process interruption")
	p.phase = func(at string) error {
		if at == phase {
			return crashed
		}
		return nil
	}
	if err := p.ChangePassphrase(newPassphrase); !errors.Is(err, crashed) {
		t.Fatalf("expected injected crash, got %v", err)
	}
}

func requireJournalOmits(t *testing.T, dir string, sensitive ...string) {
	t.Helper()
	// #nosec G304 -- fixed journal fixture in temporary directory.
	raw, err := os.ReadFile(filepath.Join(dir, rekeyJournalName))
	if err != nil {
		return
	}
	for _, value := range sensitive {
		require.NotContains(t, string(raw), value)
	}
}

func recoverRekeyTwice(t *testing.T, dir string) {
	t.Helper()
	unlock, err := acquireFlock(dir, IndexFileName+".lock")
	require.NoError(t, err)
	require.NoError(t, RecoverRekey(dir))
	require.NoError(t, RecoverRekey(dir))
	unlock()
}

func requireFileEquals(t *testing.T, path string, want []byte, msg string) {
	t.Helper()
	got, err := os.ReadFile(path) // #nosec G304 -- fixed fixture in temporary directory.
	require.NoError(t, err)
	require.Equal(t, want, got, msg)
}

func requireRecoveredSecret(t *testing.T, path, passphrase string) {
	t.Helper()
	key, err := passphraseFileKey(passphrase)
	require.NoError(t, err)
	values, err := newFileBackend(path, key).load()
	require.NoError(t, err)
	require.Equal(
		t,
		testRekeyProtectedValue,
		values[testRekeyBackendKey],
		"secret value lost after recovery",
	)
}

func TestRekeyCleanupCrashRecoveryKeepsFinalizedOutcome(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		rollback bool
	}{
		{name: "committed rekey"},
		{name: "completed rollback", rollback: true},
	} {
		for cleanupStep := 1; cleanupStep <= 4; cleanupStep++ {
			t.Run(
				fmt.Sprintf("%s/cleanup-step-%d", scenario.name, cleanupStep),
				func(t *testing.T) {
					dir, activeBlob, oldSource := finalizedCleanupFixture(t, scenario.rollback)
					requireCleanupInterruptionRecovery(t, dir, cleanupStep)
					// #nosec G304 -- fixed ciphertext fixture in a temporary directory.
					got, err := os.ReadFile(filepath.Join(dir, EncryptedFileName))
					require.NoError(t, err)
					require.Equal(t, activeBlob, got, "recovery changed the finalized blob")
					idx, err := loadIndex(filepath.Join(dir, IndexFileName))
					require.NoError(t, err)
					require.Equal(
						t,
						oldSource,
						idx.data.KeySource,
						"recovery changed finalized metadata",
					)
				},
			)
		}
	}
}

func finalizedCleanupFixture(t *testing.T, rollback bool) (string, []byte, string) {
	t.Helper()
	dir := t.TempDir()
	active, previous, oldSource := []byte(
		"new ciphertext",
	), []byte(
		"old ciphertext",
	), string(
		keySourceAutoFile,
	)
	if rollback {
		active, previous = previous, active
	}
	for name, data := range map[string][]byte{
		EncryptedFileName: active,
		rekeyBlobBackup:   previous,
		rekeyIndexBackup:  []byte("old index"),
		rekeyNextName:     []byte("next ciphertext"),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o600))
	}
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	if !rollback {
		oldSource = string(keySourcePassphrase)
	}
	idx.data.KeySource = oldSource
	require.NoError(t, idx.save())
	j := rekeyJournal{
		Version:   1,
		OldSource: string(keySourceAutoFile),
		NewSource: string(keySourcePassphrase),
		HadBlob:   true,
		Committed: true,
	}
	require.NoError(t, writeRekeyJournal(dir, j))
	return dir, active, oldSource
}

func requireCleanupInterruptionRecovery(t *testing.T, dir string, stopAt int) {
	t.Helper()
	removeCalls := 0
	interrupt := errors.New("crash during cleanup")
	err := cleanupRekeyFiles(dir, func(path string) error {
		removeCalls++
		if removeCalls == stopAt {
			return interrupt
		}
		return removeRekeyFile(path)
	})
	require.ErrorIs(t, err, interrupt)
	require.FileExists(
		t,
		filepath.Join(dir, rekeyJournalName),
		"journal must remain until backups are gone",
	)
	unlock, err := acquireFlock(dir, IndexFileName+".lock")
	require.NoError(t, err)
	require.NoError(t, RecoverRekey(dir))
	require.NoError(t, RecoverRekey(dir))
	unlock()
	for _, artifact := range []string{rekeyJournalName, rekeyBlobBackup, rekeyIndexBackup, rekeyNextName} {
		require.NoFileExists(t, filepath.Join(dir, artifact))
	}
}

func TestRecoverRekeyCleansOwnedArtifacts(t *testing.T) {
	for _, journal := range []bool{false, true} {
		t.Run(fmt.Sprintf("journal-%t", journal), func(t *testing.T) {
			dir := t.TempDir()
			names := rekeyArtifactFixtures()
			preserved := []string{
				EncryptedFileName,
				"env.yaml",
				"secrets.enc.quarantine-123",
				"user.tmp-copy",
			}
			for _, name := range append(append([]string{}, names...), preserved...) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0o600))
			}
			if journal {
				require.NoError(t, writeRekeyJournal(dir, rekeyJournal{
					Version: 1, NewSource: string(keySourcePassphrase), Committed: true,
				}))
			}
			unlock, err := acquireFlock(dir, IndexFileName+".lock")
			require.NoError(t, err)
			require.NoError(t, RecoverRekey(dir))
			require.NoError(t, RecoverRekey(dir))
			unlock()
			for _, name := range append(names, rekeyJournalName) {
				require.NoFileExists(t, filepath.Join(dir, name))
			}
			for _, name := range preserved {
				require.FileExists(t, filepath.Join(dir, name))
			}
		})
	}
}

func rekeyArtifactFixtures() []string {
	names := []string{rekeyBlobBackup, rekeyIndexBackup, rekeyNextName}
	for _, target := range []string{
		rekeyBlobBackup, rekeyIndexBackup, rekeyNextName, rekeyJournalName,
		EncryptedFileName, IndexFileName,
	} {
		names = append(names, target+".tmp-interrupted")
	}
	return names
}

func TestRecoverRekeyFinalizesRollbackBeforeCleanup(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, EncryptedFileName)
	backup := filepath.Join(dir, rekeyBlobBackup)
	require.NoError(t, os.WriteFile(active, []byte("new ciphertext"), 0o600))
	require.NoError(t, os.WriteFile(backup, []byte("old ciphertext"), 0o600))
	blockedBackup := filepath.Join(dir, rekeyIndexBackup)
	require.NoError(t, os.Mkdir(blockedBackup, 0o700))
	require.NoError(
		t,
		os.WriteFile(filepath.Join(blockedBackup, "child"), []byte("block removal"), 0o600),
	)
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.data.KeySource = string(keySourcePassphrase)
	require.NoError(t, idx.save())
	require.NoError(t, writeRekeyJournal(dir, rekeyJournal{
		Version:   1,
		OldSource: string(keySourceAutoFile),
		NewSource: string(keySourcePassphrase),
		HadBlob:   true,
	}))

	unlock, err := acquireFlock(dir, IndexFileName+".lock")
	require.NoError(t, err)
	require.Error(t, RecoverRekey(dir), "cleanup should stop at the blocked index backup")
	j, err := readRekeyJournal(dir)
	require.NoError(t, err)
	require.True(t, j.Committed, "rollback outcome must be durable before backup cleanup")
	require.NoFileExists(
		t,
		backup,
		"blob backup should have been deleted before the blocked artifact",
	)
	require.NoError(t, os.Remove(filepath.Join(blockedBackup, "child")))
	require.NoError(t, os.Remove(blockedBackup))
	require.NoError(t, RecoverRekey(dir))
	unlock()

	// #nosec G304 -- fixed ciphertext fixture in a temporary directory.
	got, err := os.ReadFile(active)
	require.NoError(t, err)
	require.Equal(t, []byte("old ciphertext"), got, "retry must preserve the completed rollback")
	idx, err = loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	require.Equal(t, string(keySourceAutoFile), idx.data.KeySource)
	require.NoFileExists(t, filepath.Join(dir, rekeyJournalName))
}

func TestCleanupRecoveryRemovesOldAutomaticKeyBackup(t *testing.T) {
	p := testAutomaticProtectionFixture(t)
	dir := p.dir
	// #nosec G304 -- generated automatic key fixture in a temporary directory.
	oldKey, err := os.ReadFile(filepath.Join(dir, KeyFileName))
	require.NoError(t, err)
	p.phase = func(at string) error {
		if at == testRekeyCommittedPhase {
			return errors.New("interrupt after commit")
		}
		return nil
	}
	require.Error(t, p.SetPassphrase("cleanup-new-passphrase"))

	oldIdentity, err := age.ParseX25519Identity(strings.TrimSpace(string(oldKey)))
	require.NoError(t, err)
	oldKeyFile := &fileKey{identity: oldIdentity, source: keySourceAutoFile}
	values, err := newFileBackend(filepath.Join(dir, rekeyBlobBackup), oldKeyFile).load()
	require.NoError(t, err, "old automatic key must expose stale backup before recovery")
	require.Equal(t, "keep-after-rollback", values[testRekeyBackendKey])

	requireCleanupInterruptionRecovery(t, dir, 2)
	_, err = os.Stat(filepath.Join(dir, rekeyBlobBackup))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestRekeyAutomaticTransitionAndReset(t *testing.T) {
	dir := t.TempDir()
	// Avoid dependency on an OS credential service by directly initializing
	// the supported local automatic key source.
	key, err := resolveAutoKey(
		dir,
		fileKeyStore{path: filepath.Join(dir, KeyFileName)},
		keySourceAutoFile,
	)
	require.NoError(t, err)
	require.NoError(
		t,
		newFileBackend(
			filepath.Join(dir, EncryptedFileName),
			key,
		).store(map[string]string{"one/TOKEN": "rekey-first-value", "two/TOKEN": "second"}), // #nosec G101 -- fixtures.
	)
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.data.KeySource = string(keySourceAutoFile)
	for _, ctx := range []string{"one", "two"} {
		idx.put(
			SecretMeta{
				Name:    testResolverToken,
				Context: ctx,
				Kind:    KindSecret,
				Backend: BackendFile,
			},
		)
	}
	idx.put(SecretMeta{Name: "KEYRING", Context: "one", Kind: KindSecret, Backend: BackendKeyring})
	require.NoError(t, idx.save())
	envPath := filepath.Join(dir, "env.yaml")
	require.NoError(t, os.WriteFile(envPath, []byte("untouched"), 0o600))
	p := testProtectionManager(t, dir, "")
	require.NoError(t, p.SetPassphrase("test-long-passphrase"))
	idx, err = loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	require.Equal(t, string(keySourcePassphrase), idx.data.KeySource)
	p.resolver = DefaultUnlockResolver{ExplicitPassphrase: "test-long-passphrase"}
	require.NoError(t, p.RemovePassphrase())
	idx, err = loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	automatic, err := openExistingFileKeyWithResolver(dir, idx, DefaultUnlockResolver{})
	require.NoError(t, err)
	value, err := newFileBackend(filepath.Join(dir, EncryptedFileName), automatic).get("two/TOKEN")
	require.NoError(t, err)
	require.Equal(t, "second", value)
	quarantine, err := p.ResetFileStore()
	require.NoError(t, err)
	require.FileExists(t, quarantine)
	idx, err = loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	if len(fileEntries(idx)) != 0 || idx.data.KeySource != "" {
		t.Fatal("reset left file metadata")
	}
	if _, exists := idx.get("one", "KEYRING"); !exists {
		t.Fatal("reset removed keyring entry")
	}
	// #nosec G304 -- environment fixture in temporary directory.
	if raw, err := os.ReadFile(envPath); err != nil || string(raw) != "untouched" {
		t.Fatal("reset changed environment store")
	}
}

func TestRememberVerifiesCredentialAndForgetDoesNotChangeBlob(t *testing.T) {
	dir := t.TempDir()
	credential := "remember-test-passphrase"
	key := testPassphraseFileKey(t, credential)
	path := filepath.Join(dir, EncryptedFileName)
	require.NoError(
		t,
		newFileBackend(path, key).store(map[string]string{testRekeyBackendKey: "plaintext"}),
	)
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.data.KeySource = string(keySourcePassphrase)
	require.NoError(t, idx.save())
	p := testProtectionManager(t, dir, credential)
	saved := ""
	p.saveRemembered = func(value string) error { saved = value; return nil }
	p.readRemembered = func() (string, error) { return saved, nil }
	p.forgetRemembered = func() error { saved = ""; return nil }
	if err = p.Remember("wrong-passphrase"); !errors.Is(err, ErrUnlockFailed) {
		t.Fatalf("unverified remember accepted: %v", err)
	}
	require.Equal(t, "", saved, "stored invalid unlock material")
	require.NoError(t, p.Remember(credential))
	status, err := p.Status()
	require.NoError(t, err)
	require.True(t, status.Remembered)
	before, err := os.ReadFile(path) // #nosec G304 -- fixed fixture in temporary directory.
	require.NoError(t, err)
	require.NoError(t, p.Forget())
	after, err := os.ReadFile(path) // #nosec G304 -- fixed fixture in temporary directory.
	require.NoError(t, err)
	require.Empty(t, saved, "forget preserved credential")
	require.Equal(t, before, after, "forget altered store")
}

func TestRekeyRecoveryPreservesConcurrentCatalogMigration(t *testing.T) {
	dir := t.TempDir()
	p := testProtectionManager(t, dir, "")
	require.NoError(t, p.SetPassphrase("original-test-passphrase"))
	p.resolver = DefaultUnlockResolver{ExplicitPassphrase: "original-test-passphrase"}
	p.phase = func(phase string) error {
		if phase == "metadata" {
			return errors.New("crash")
		}
		return nil
	}
	if err := p.ChangePassphrase("replacement-test-passphrase"); err == nil {
		t.Fatal("crash injection failed")
	}
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.put(
		SecretMeta{
			Name:    "ADDED_BY_MIGRATION",
			Context: testContext,
			Kind:    KindSecret,
			Backend: BackendKeyring,
		},
	)
	require.NoError(t, idx.save())
	require.NoError(t, RecoverRekey(dir))
	idx, err = loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	if _, exists := idx.get(testContext, "ADDED_BY_MIGRATION"); !exists {
		t.Fatal("recovery reverted unrelated catalog migration")
	}
}

func TestResetCrashRecovery(t *testing.T) {
	for _, phase := range []string{"reset-journal", "reset-quarantined", "reset-metadata", "reset-committed"} {
		t.Run(phase, func(t *testing.T) {
			p := testAutomaticProtectionFixture(t)
			dir := p.dir
			blob := filepath.Join(dir, EncryptedFileName)
			before, err := os.ReadFile(blob) // #nosec G304 -- fixed fixture in temporary directory.
			require.NoError(t, err)
			p.phase = func(at string) error {
				if at == phase {
					return errors.New("simulated crash")
				}
				return nil
			}
			if _, err = p.ResetFileStore(); err == nil {
				t.Fatal("reset fault injection did not fire")
			}
			require.NoError(t, RecoverRekey(dir))
			require.NoError(t, RecoverRekey(dir))
			idx, err := loadIndex(filepath.Join(dir, IndexFileName))
			require.NoError(t, err)
			if phase == "reset-committed" {
				require.Empty(t, fileEntries(idx))
				require.Empty(t, idx.data.KeySource)
				require.NoFileExists(t, blob)
				quarantines, err := filepath.Glob(filepath.Join(dir, "secrets.enc.quarantine-*"))
				require.NoError(t, err)
				require.Len(t, quarantines, 1, "committed reset lost quarantine")
			} else {
				// #nosec G304 -- fixed ciphertext fixture in temporary directory.
				after, err := os.ReadFile(blob)
				require.NoError(t, err)
				require.Equal(t, before, after, "reset rollback did not restore ciphertext")
				require.Len(t, fileEntries(idx), 1)
				require.Equal(t, string(keySourceAutoFile), idx.data.KeySource)
			}
		})
	}
}

func TestResetRequiresUnchangedConfirmationList(t *testing.T) {
	dir := t.TempDir()
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.put(
		SecretMeta{
			Name:    "ADDED_AFTER_CONFIRMATION",
			Context: testContext,
			Kind:    KindSecret,
			Backend: BackendFile,
		},
	)
	require.NoError(t, idx.save())
	p := testProtectionManager(t, dir, "")
	if _, err = p.ResetFileStoreIfUnchanged([]SecretMeta{}); err == nil {
		t.Fatal("reset removed an unconfirmed entry")
	}
	idx, err = loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	if len(fileEntries(idx)) != 1 {
		t.Fatal("failed confirmation check mutated the catalog")
	}
}

func TestProtectionStatusNeverPromptsAndRememberRequiresCiphertext(t *testing.T) {
	dir := t.TempDir()
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.data.KeySource = string(keySourcePassphrase)
	require.NoError(t, idx.save())
	prompted := false
	p := testProtectionManager(t, dir, "")
	p.resolver = DefaultUnlockResolver{
		LookupEnv:      func(string) string { return "" },
		ReadRemembered: func() (string, error) { return "", nil },
		Prompt:         func(context.Context, UnlockRequest) (string, error) { prompted = true; return "", nil },
	}
	require.ErrorIs(t, p.Remember("unverifiable-passphrase"), ErrSecretNotFound)
	status, err := p.Status()
	require.NoError(t, err)
	require.Equal(t, SecretMissing, status.Availability)
	require.ErrorIs(t, p.ChangePassphrase("replacement-for-missing-blob"), ErrSecretNotFound)
	key := testPassphraseFileKey(t, "actual-passphrase")
	require.NoError(
		t,
		newFileBackend(filepath.Join(dir, EncryptedFileName), key).store(map[string]string{}),
	)
	status, err = p.Status()
	require.NoError(t, err)
	require.Equal(t, SecretLocked, status.Availability)
	require.False(t, prompted, "status prompted for a passphrase")
	if err = p.SetPassphrase(
		"replacement-passphrase",
	); err == nil ||
		!strings.Contains(err.Error(), "change-passphrase") {
		t.Fatal("set-passphrase silently changed passphrase protection")
	}
}

func testAutomaticProtectionFixture(t *testing.T) *ProtectionManager {
	t.Helper()
	dir := t.TempDir()
	key, err := resolveAutoKey(
		dir,
		fileKeyStore{path: filepath.Join(dir, KeyFileName)},
		keySourceAutoFile,
	)
	require.NoError(t, err)
	values := map[string]string{testRekeyBackendKey: "keep-after-rollback"}
	require.NoError(t, newFileBackend(filepath.Join(dir, EncryptedFileName), key).store(values))
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.data.KeySource = string(keySourceAutoFile)
	idx.put(
		SecretMeta{
			Name:    testResolverToken,
			Context: testContext,
			Kind:    KindSecret,
			Backend: BackendFile,
		},
	)
	require.NoError(t, idx.save())
	return testProtectionManager(t, dir, "")
}

func TestInvalidRecoveryJournalDoesNotChangeStore(t *testing.T) {
	dir := t.TempDir()
	blob := filepath.Join(dir, EncryptedFileName)
	require.NoError(t, os.WriteFile(blob, []byte("original ciphertext fixture"), 0o600))
	j := rekeyJournal{Version: 1, OldSource: "unknown", NewSource: string(keySourcePassphrase)}
	require.NoError(t, writeRekeyJournal(dir, j))
	require.Error(t, RecoverRekey(dir))
	raw, err := os.ReadFile(blob) // #nosec G304 -- fixed fixture in temporary directory.
	require.NoError(t, err)
	require.Equal(t, "original ciphertext fixture", string(raw))
	j.OldSource = ""
	j.Reset = true
	j.Quarantine = "secrets.enc.quarantine-test"
	j.Entries = []SecretMeta{
		{
			Name:    testResolverToken,
			Kind:    KindSecret,
			Backend: BackendFile,
			Value:   "plaintext fixture",
		},
	}
	require.NoError(t, writeRekeyJournal(dir, j))
	require.Error(t, RecoverRekey(dir))
	raw, err = os.ReadFile(blob) // #nosec G304 -- fixed fixture in temporary directory.
	require.NoError(t, err)
	require.Equal(t, "original ciphertext fixture", string(raw))
}

func testPassphraseProtectionFixture(t *testing.T, passphrase string) *ProtectionManager {
	t.Helper()
	dir := t.TempDir()
	key := testPassphraseFileKey(t, passphrase)
	values := map[string]string{testRekeyBackendKey: testRekeyProtectedValue}
	require.NoError(t, newFileBackend(filepath.Join(dir, EncryptedFileName), key).store(values))
	idx, err := loadIndex(filepath.Join(dir, IndexFileName))
	require.NoError(t, err)
	idx.data.KeySource = string(keySourcePassphrase)
	idx.put(
		SecretMeta{
			Name:    testResolverToken,
			Context: testContext,
			Kind:    KindSecret,
			Backend: BackendFile,
		},
	)
	require.NoError(t, idx.save())
	return testProtectionManager(t, dir, passphrase)
}

func TestProductionPassphraseEncryptionCompatibility(t *testing.T) {
	const (
		passphrase = "production compatibility test passphrase"
		value      = "exact recovered production fixture value"
	)
	key := backendKey("default", "LEGACY")
	dir := t.TempDir()
	resolver := DefaultUnlockResolver{ExplicitPassphrase: passphrase}
	manager := NewProtectionManager(dir, resolver)
	require.NoError(t, manager.SetPassphrase(passphrase))

	indexPath := filepath.Join(dir, IndexFileName)
	idx, err := loadIndex(indexPath)
	require.NoError(t, err)
	require.Equal(t, string(keySourcePassphrase), idx.data.KeySource)
	require.Equal(t, string(keySourcePassphrase), idx.data.FileStore.KeySource)
	fk, err := openExistingFileKeyWithResolver(dir, idx, resolver)
	require.NoError(t, err)
	blobPath := filepath.Join(dir, EncryptedFileName)
	initialBlob, err := os.ReadFile(blobPath) // #nosec G304 -- isolated test directory.
	require.NoError(t, err)
	assertScryptHeader(t, initialBlob, "18")
	backend := newFileBackend(blobPath, fk)
	values, err := backend.load()
	require.NoError(t, err)
	require.Empty(t, values)
	require.NoError(t, backend.set(key, value))

	freshKey, err := openExistingFileKeyWithResolver(dir, idx, resolver)
	require.NoError(t, err)
	values, err = newFileBackend(blobPath, freshKey).load()
	require.NoError(t, err)
	require.Equal(t, map[string]string{key: value}, values)
	blob, err := os.ReadFile(blobPath) // #nosec G304 -- isolated test directory.
	require.NoError(t, err)
	assertScryptHeader(t, blob, "18")
	assertProductionFilePermissions(t, blobPath)

	wrongKey, err := openExistingFileKeyWithResolver(dir, idx,
		DefaultUnlockResolver{ExplicitPassphrase: "incorrect compatibility passphrase"})
	require.NoError(t, err)
	values, err = newFileBackend(blobPath, wrongKey).load()
	require.ErrorIs(t, err, ErrUnlockFailed)
	require.Nil(t, values)
	unchanged, err := os.ReadFile(blobPath) // #nosec G304 -- isolated test directory.
	require.NoError(t, err)
	require.Equal(t, blob, unchanged)
	assertProductionLegacyCompatibility(t, resolver, blob, map[string]string{key: value})
}

func assertProductionFilePermissions(t *testing.T, path string) {
	t.Helper()
	const windowsOS = "windows"
	if runtime.GOOS == windowsOS {
		return
	}
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func assertProductionLegacyCompatibility(
	t *testing.T, resolver UnlockMaterialResolver, blob []byte, expected map[string]string,
) {
	t.Helper()

	// Reuse the production ciphertext with the catalog layout of older CLIs.
	legacyDir := t.TempDir()
	legacyBlobPath := filepath.Join(legacyDir, EncryptedFileName)
	legacyIndexPath := filepath.Join(legacyDir, IndexFileName)
	legacyCatalog := []byte(
		"contexts:\n  default:\n    LEGACY:\n      name: LEGACY\n      context: default\n      kind: secret\n",
	)
	require.NoError(
		t,
		os.WriteFile(legacyBlobPath, blob, 0o600),
	) // #nosec G703 -- isolated test directory.
	require.NoError(t, os.WriteFile(legacyIndexPath, legacyCatalog, 0o600))
	legacyIdx, err := loadIndex(legacyIndexPath)
	require.NoError(t, err)
	require.Empty(t, legacyIdx.data.KeySource)
	registry, ok := newSystemBackendRegistry(legacyDir, resolver).(*systemBackendRegistry)
	require.True(t, ok)
	present, conclusive := registry.probeFile(legacyIdx, backendKey("default", "LEGACY"))
	require.True(t, present)
	require.True(t, conclusive)
	legacyKey, err := openPassphraseFileKeyWithResolver(resolver)
	require.NoError(t, err)
	values, err := newFileBackend(legacyBlobPath, legacyKey).load()
	require.NoError(t, err)
	require.Equal(t, expected, values)
	legacyBlobAfter, err := os.ReadFile(legacyBlobPath) // #nosec G304 -- isolated test directory.
	require.NoError(t, err)
	require.Equal(t, blob, legacyBlobAfter)
	legacyCatalogAfter, err := os.ReadFile(
		legacyIndexPath,
	) // #nosec G304 -- isolated test directory.
	require.NoError(t, err)
	require.Equal(t, legacyCatalog, legacyCatalogAfter)
}
