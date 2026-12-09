package extract

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

const (
	payloadBody = "payload"
	realFile    = "pkg/real.txt"
)

// extractLayout returns <tmp>/dest, the extraction root, and <tmp>/outside,
// a sibling directory that no extraction may write to.
func extractLayout(t *testing.T) (dest, outside string) {
	t.Helper()

	base := t.TempDir()
	dest = filepath.Join(base, "dest")
	outside = filepath.Join(base, "outside")
	for _, dir := range []string{dest, outside} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	return dest, outside
}

func requireSymlinks(t *testing.T) {
	t.Helper()

	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Symlink(".", probe); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// assertEmptyDir fails if dir holds anything: nothing may land outside the root.
func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Errorf("unexpected %s written outside the destination", filepath.Join(dir, entry.Name()))
	}
}

func extractExpectingRejection(t *testing.T, entries []tarEntry, dest string) {
	t.Helper()

	if err := Extract(newTarGz(t, entries), dest); err == nil {
		t.Fatal("Extract succeeded, want an error")
	}
}

func TestExtract_SymlinkChainThroughParentLinkIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, outside := extractLayout(t)

	// p/q -> .. resolves to dest; c -> p/q/.. looks like dest/a to a lexical
	// check but resolves to dest/.., one level above the destination.
	extractExpectingRejection(t, []tarEntry{
		{name: "p", directory: true},
		{name: "p/q", linkTarget: "..", symlink: true},
		{name: "c", linkTarget: "p/q/..", symlink: true},
		{name: "c/outside/planted.txt", body: "x"},
	}, dest)

	assertEmptyDir(t, outside)
	if _, err := os.Lstat(filepath.Join(filepath.Dir(dest), "planted.txt")); err == nil {
		t.Error("file planted next to the destination")
	}
}

func TestExtract_SymlinkChainOrderedLinkFirstIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, outside := extractLayout(t)

	// The first link crosses a path that does not exist yet; a later entry
	// turns p/q into a link to dest/.. and c then resolves above dest.
	extractExpectingRejection(t, []tarEntry{
		{name: "c", linkTarget: "p/q/..", symlink: true},
		{name: "p", directory: true},
		{name: "p/q", linkTarget: "..", symlink: true},
		{name: "c/outside/planted.txt", body: "x"},
	}, dest)

	assertEmptyDir(t, outside)
}

func TestExtract_FileThroughExistingSymlinkDirIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, outside := extractLayout(t)
	if err := os.Symlink(outside, filepath.Join(dest, "link")); err != nil {
		t.Fatal(err)
	}

	extractExpectingRejection(t, []tarEntry{{name: "link/planted.txt", body: "x"}}, dest)

	assertEmptyDir(t, outside)
}

func TestExtract_FileOverExistingSymlinkLeafIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, outside := extractLayout(t)
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dest, "leaf")); err != nil {
		t.Fatal(err)
	}

	extractExpectingRejection(t, []tarEntry{{name: "leaf", body: "overwritten"}}, dest)

	// #nosec G304 -- test-owned path in t.TempDir()
	got, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original" {
		t.Errorf("file outside the destination was overwritten: %q", got)
	}
}

func TestExtract_HardLinkThroughExistingSymlinkDirIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, outside := extractLayout(t)
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dest, "link")); err != nil {
		t.Fatal(err)
	}

	extractExpectingRejection(t, []tarEntry{
		{name: "copy.txt", linkTarget: "link/secret.txt"},
	}, dest)

	if _, err := os.Lstat(filepath.Join(dest, "copy.txt")); err == nil {
		t.Error("hard link to a file outside the destination was created")
	}
}

func TestExtract_HardLinkToSymlinkIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, _ := extractLayout(t)

	// inner/alias resolves inside dest, but on Linux os.Link links the symlink
	// itself, and its relative target resolves above dest at the root.
	extractExpectingRejection(t, []tarEntry{
		{name: "existing", directory: true},
		{name: "existing/workspace.json", body: payloadBody},
		{name: "inner", directory: true},
		{name: "inner/alias", linkTarget: "../existing/workspace.json", symlink: true},
		{name: "workspace.json", linkTarget: "inner/alias"},
	}, dest)

	if _, err := os.Lstat(filepath.Join(dest, "workspace.json")); err == nil {
		t.Error("hard link to a symlink was created")
	}
}

func TestExtract_ParentReferenceEntriesAreRejected(t *testing.T) {
	for _, name := range []string{
		"../planted.txt",
		"a/../../planted.txt",
		"p/q/../../../planted.txt",
		etcPasswd,
	} {
		t.Run(name, func(t *testing.T) {
			dest, outside := extractLayout(t)

			extractExpectingRejection(t, []tarEntry{{name: name, body: "x"}}, dest)

			assertEmptyDir(t, outside)
			if _, err := os.Lstat(filepath.Join(filepath.Dir(dest), "planted.txt")); err == nil {
				t.Error("file planted next to the destination")
			}
		})
	}
}

func TestExtract_SymlinkTargetsOutsideAreRejected(t *testing.T) {
	requireSymlinks(t)
	for _, linkTarget := range []string{"../../outside", "../../../x", "/nonexistent-abs-target"} {
		t.Run(linkTarget, func(t *testing.T) {
			dest, _ := extractLayout(t)

			extractExpectingRejection(t, []tarEntry{
				{name: "sub", directory: true},
				{name: "sub/link", linkTarget: linkTarget, symlink: true},
			}, dest)
		})
	}
}

func TestExtract_LinksInsideDestinationStillWork(t *testing.T) {
	requireSymlinks(t)
	dest, _ := extractLayout(t)

	entries := []tarEntry{
		{name: "pkg", directory: true},
		{name: realFile, body: payloadBody},
		{name: "pkg/sub", directory: true},
		{name: "pkg/sub/up", linkTarget: "../real.txt", symlink: true},
		{name: "pkg/sub/dir-up", linkTarget: "..", symlink: true},
		{name: "pkg/missing-yet", linkTarget: "later.txt", symlink: true},
		{name: "pkg/later.txt", body: "later"},
		{name: "pkg/hard.txt", linkTarget: realFile},
		{name: "pkg/sub/dir-up/via-link.txt", body: "through a link inside dest"},
	}
	if err := Extract(newTarGz(t, entries), dest); err != nil {
		t.Fatalf("Extract: %v", err)
	}

	for rel, want := range map[string]string{
		realFile:           payloadBody,
		"pkg/sub/up":       "payload",
		"pkg/missing-yet":  "later",
		"pkg/hard.txt":     "payload",
		"pkg/via-link.txt": "through a link inside dest",
	} {
		// #nosec G304 -- test-owned path in t.TempDir()
		got, err := os.ReadFile(filepath.Join(dest, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
}

func TestExtract_DestinationReachedThroughSymlinkStillWorks(t *testing.T) {
	requireSymlinks(t)
	dest, _ := extractLayout(t)
	linked := filepath.Join(filepath.Dir(dest), "linked-dest")
	if err := os.Symlink(dest, linked); err != nil {
		t.Fatal(err)
	}

	entries := []tarEntry{
		{name: "d", directory: true},
		{name: "d/f.txt", body: "ok"},
		{name: "d/l", linkTarget: "f.txt", symlink: true},
	}
	if err := Extract(newTarGz(t, entries), linked); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "d", "l")); err != nil {
		t.Errorf("extracted link not usable: %v", err)
	}
}

// OCI feature layers open with an entry for the archive root ("./"), and
// StripLevels turns a "top/" entry into the root too. The destination may
// not exist yet, as for the feature cache's "extracted" directory.
func TestExtract_RootDirectoryEntryStillWorks(t *testing.T) {
	tests := []struct {
		name    string
		entries []tarEntry
		options []Option
		want    string
	}{
		{
			name: "dot slash",
			entries: []tarEntry{
				{name: "./", directory: true},
				{name: "./devcontainer-feature.json", body: "{}"},
				{name: "./sub/", directory: true},
				{name: "./sub/install.sh", body: "#!/bin/sh"},
			},
			want: "sub/install.sh",
		},
		{
			name: "stripped top directory",
			entries: []tarEntry{
				{name: "top/", directory: true},
				{name: "top/bin/", directory: true},
				{name: "top/bin/tool", body: "x"},
			},
			options: []Option{StripLevels(1)},
			want:    "bin/tool",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "extracted")
			if err := Extract(newTarGz(t, tt.entries), dest, tt.options...); err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(tt.want))); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestExtract_RootDirectoryEntryThroughSymlinkedDestinationStillWorks(t *testing.T) {
	requireSymlinks(t)
	dest, _ := extractLayout(t)
	linked := filepath.Join(filepath.Dir(dest), "linked-dest")
	if err := os.Symlink(dest, linked); err != nil {
		t.Fatal(err)
	}

	entries := []tarEntry{{name: "./", directory: true}, {name: "./f.txt", body: "ok"}}
	if err := Extract(newTarGz(t, entries), linked); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "f.txt")); err != nil {
		t.Error(err)
	}
}

func TestExtract_DirectoryThroughExistingSymlinkDirIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, outside := extractLayout(t)
	if err := os.Symlink(outside, filepath.Join(dest, "link")); err != nil {
		t.Fatal(err)
	}

	extractExpectingRejection(t, []tarEntry{{name: "link/sub/", directory: true}}, dest)
	assertEmptyDir(t, outside)
}

func TestExtract_RelativeDestinationStillWorks(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)

	if err := Extract(newTarGz(t, []tarEntry{{name: "x/y.txt", body: "ok"}}), "out"); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "out", "x", "y.txt")); err != nil {
		t.Error(err)
	}
}

func zipBytesTo(t *testing.T, name, body string) string {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(archive, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return archive
}

func TestUnzipFolder_FileThroughExistingSymlinkDirIsRejected(t *testing.T) {
	requireSymlinks(t)
	dest, outside := extractLayout(t)
	if err := os.Symlink(outside, filepath.Join(dest, "link")); err != nil {
		t.Fatal(err)
	}

	err := UnzipFolder(zipBytesTo(t, "link/planted.txt", "x"), dest)
	if err == nil {
		t.Fatal("UnzipFolder succeeded, want an error")
	}
	assertEmptyDir(t, outside)
}

func TestUnzipFolder_ParentReferenceEntryIsRejected(t *testing.T) {
	dest, outside := extractLayout(t)

	if err := UnzipFolder(zipBytesTo(t, "../outside/planted.txt", "x"), dest); err == nil {
		t.Fatal("UnzipFolder succeeded, want an error")
	}
	assertEmptyDir(t, outside)
}

func TestUnzipFolder_SymlinkedDestinationStillWorks(t *testing.T) {
	requireSymlinks(t)
	dest, _ := extractLayout(t)
	linked := filepath.Join(filepath.Dir(dest), "linked-dest")
	if err := os.Symlink(dest, linked); err != nil {
		t.Fatal(err)
	}

	if err := UnzipFolder(zipBytesTo(t, "d/f.txt", "ok"), linked); err != nil {
		t.Fatalf("UnzipFolder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "d", "f.txt")); err != nil {
		t.Error(err)
	}
}
