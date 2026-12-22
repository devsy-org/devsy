package changes

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type file struct {
	name, body, link string
	mode             int64
}

func archive(t *testing.T, files ...file) *bytes.Reader {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, f := range files {
		h := &tar.Header{
			Name: "app/" + f.name, Mode: f.mode, Size: int64(len(f.body)), Typeflag: tar.TypeReg,
		}
		if f.link != "" {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, f.link, 0
		}
		require.NoError(t, w.WriteHeader(h))
		_, err := w.Write([]byte(f.body))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return bytes.NewReader(out.Bytes())
}

const (
	trackedLog = "keep.log"
	source     = "main.go"
)

func TestPatchAppliesToTheStartingFiles(t *testing.T) {
	ctx := context.Background()
	recorder, err := New(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, recorder.Close()) })

	start := []file{
		{name: ".gitignore", body: "node_modules/\n*.log\n", mode: 0o644},
		{name: trackedLog, body: "tracked\n", mode: 0o644},
		{name: source, body: "one\n", mode: 0o644},
		{name: "gone.txt", body: "bye\n", mode: 0o644},
		{name: ".git/config", body: "[core]\n", mode: 0o644},
	}
	require.NoError(t, recorder.Base(ctx, archive(t, start...)))
	patch, err := recorder.Patch(ctx, archive(
		t,
		start[0],
		file{name: trackedLog, body: "changed\n", mode: 0o644},
		file{name: source, body: "two\n", mode: 0o644},
		file{name: "new dir/run \"me\".sh", body: "#!/bin/sh\n", mode: 0o755},
		file{name: "bin.dat", body: "\x00\x01\x02", mode: 0o644},
		file{name: "link", link: source},
		file{name: "node_modules/dep/index.js", body: "ignored\n", mode: 0o644},
		file{name: "debug.log", body: "ignored\n", mode: 0o644},
		file{name: ".git/hooks/pre-commit", body: "evil\n", mode: 0o755},
		file{name: "sub/.GIT/config", body: "evil\n", mode: 0o644},
	))
	require.NoError(t, err)
	assert.NotContains(t, string(patch), "node_modules/dep")
	assert.NotContains(t, string(patch), "debug.log")
	assert.NotContains(t, string(patch), "evil")

	work := t.TempDir()
	for _, f := range start[:4] {
		require.NoError(t, os.WriteFile(filepath.Join(work, f.name), []byte(f.body), 0o600))
	}
	apply := exec.Command("git", "apply", "--whitespace=nowarn", "-")
	apply.Dir, apply.Stdin = work, bytes.NewReader(patch)
	output, err := apply.CombinedOutput()
	require.NoError(t, err, string(output))

	for name, want := range map[string]string{
		trackedLog: "changed\n", source: "two\n", "bin.dat": "\x00\x01\x02",
		"new dir/run \"me\".sh": "#!/bin/sh\n",
	} {
		got, err := os.ReadFile(filepath.Clean(filepath.Join(work, name)))
		require.NoError(t, err)
		assert.Equal(t, want, string(got), name)
	}
	assert.NoFileExists(t, filepath.Join(work, "gone.txt"))
	target, err := os.Readlink(filepath.Join(work, "link"))
	require.NoError(t, err)
	assert.Equal(t, source, target)
}

func TestUnchangedWorkspaceGivesEmptyPatch(t *testing.T) {
	ctx := context.Background()
	recorder, err := New(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, recorder.Close()) })
	same := file{name: "a", body: "a\n", mode: 0o644}
	_, err = recorder.Patch(ctx, archive(t, same))
	require.Error(t, err)
	require.NoError(t, recorder.Base(ctx, archive(t, same)))
	patch, err := recorder.Patch(ctx, archive(t, same))
	require.NoError(t, err)
	assert.Empty(t, patch)
}
