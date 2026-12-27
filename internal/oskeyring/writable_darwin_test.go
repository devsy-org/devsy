package oskeyring

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSetWithoutDefaultKeychainDoesNotWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	require.ErrorIs(t, Set("sh.devsy.test", "probe", "1"), ErrNoDefaultKeychain)
}

func TestKeychainExists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "login.keychain-db")
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	require.True(t, keychainExists("    \""+path+"\"\n"))
	require.False(t, keychainExists("    \""+path+".missing\"\n"))
	require.False(t, keychainExists("\n"))
}

func TestWritableWithLoginKeychain(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("asserts the keychain of a CI runner")
	}

	require.True(t, writable())
}
