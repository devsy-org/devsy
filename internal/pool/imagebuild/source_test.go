package imagebuild

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/pooltest"
	"github.com/stretchr/testify/require"
)

func TestCloneLocalCheckoutCopiesOnlyTheCommit(t *testing.T) {
	dir, commit := pooltest.Checkout(t, `{"image":"base"}`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secret.env"), []byte("x"), 0o600))
	source := Source{Repo: "https://example.test/org/app.git", Local: dir}
	for _, ref := range []string{"", "main", commit} {
		source.Ref = ref
		got, err := source.Clone(t.Context(), t.TempDir(), io.Discard)
		require.NoError(t, err)
		require.Equal(t, commit, got.Commit)
		require.Equal(t, "app", filepath.Base(got.Dir))
		require.NoFileExists(t, filepath.Join(got.Dir, "secret.env"))
		require.FileExists(t, filepath.Join(got.Dir, pooltest.ConfigPath))
	}
}

func TestCloneRefusesUnknownRef(t *testing.T) {
	dir, _ := pooltest.Checkout(t, `{"image":"base"}`)
	for _, ref := range []string{"missing", "--upload-pack=x"} {
		source := Source{Repo: "https://example.test/app", Ref: ref, Local: dir}
		_, err := source.Clone(t.Context(), t.TempDir(), io.Discard)
		require.Error(t, err)
	}
}

func TestSidecarNeedsStaticBinary(t *testing.T) {
	file := filepath.Join(t.TempDir(), "devsy")
	require.NoError(t, os.WriteFile(file, []byte("#!/bin/sh\n"), 0o600))
	require.ErrorContains(t, checkStatic(file), "--local-sidecar-image")
}
