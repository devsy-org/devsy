package specbuild

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/stretchr/testify/require"
)

func TestLoaderNestingPrescan(t *testing.T) {
	const limit = 1 << 20
	for _, tc := range []struct {
		name, contents, field string
	}{
		{"arrays", strings.Repeat("[", limit), fieldDevcontainerPath},
		{"objects", deepObjects(limit), fieldDevcontainerPath},
		{"deep parent", deepObjects(limit), fieldExtends},
		{"threshold", deepObjects(512), fieldDevcontainerPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := loaderRoot(t)
			name := "devcontainer.json"
			if tc.name == "deep parent" {
				writeDocument(t, root, name, `{"extends":"parent.json"}`)
				writeDocument(t, root, "parent.json", tc.contents)
			} else {
				writeDocument(t, root, name, tc.contents)
			}
			_, err := load(root, name)
			require.Equal(
				t,
				&spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfigDepth, Field: tc.field},
				err,
			)
		})
	}
}

func deepObjects(size int) string {
	const prefix = `{"a":`
	n := (size - 1) / (len(prefix) + 1)
	return strings.Repeat(prefix, n) + "0" + strings.Repeat("}", n) +
		strings.Repeat(" ", size-1-n*(len(prefix)+1))
}

func TestLoaderChainDepthBoundaries(t *testing.T) {
	for _, n := range []int{8, 9} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			root := loaderRoot(t)
			for i := range n - 1 {
				writeDocument(
					t,
					root,
					documentName(i),
					fmt.Sprintf(`{"extends":%q}`, documentName(i+1)),
				)
			}
			writeDocument(t, root, documentName(n-1), `{"image":"base"}`)
			doc, err := load(root, documentName(0))
			if n == 8 {
				require.NoError(t, err)
				require.Equal(t, "base", doc["image"])
				return
			}
			require.Equal(t, refused(fieldExtends), err)
		})
	}
}

func TestLoaderDocumentCountBoundaries(t *testing.T) {
	for _, n := range []int{32, 33} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			root := loaderRoot(t)
			refs := make([]string, n-1)
			for i := range refs {
				refs[i] = documentName(i)
				writeDocument(t, root, refs[i], `{}`)
			}
			rootDoc, err := json.Marshal(document{"extends": refs})
			require.NoError(t, err)
			writeDocument(t, root, "devcontainer.json", string(rootDoc))
			_, err = load(root, "devcontainer.json")
			if n == 32 {
				require.NoError(t, err)
				return
			}
			require.Equal(t, refused(fieldExtends), err)
		})
	}
}

func TestLoaderFileSizeBoundaries(t *testing.T) {
	for _, size := range []int{1 << 20, (1 << 20) + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			root := loaderRoot(t)
			writeDocument(t, root, "devcontainer.json", `{}`+strings.Repeat(" ", size-2))
			_, err := load(root, "devcontainer.json")
			if size == 1<<20 {
				require.NoError(t, err)
				return
			}
			require.Equal(t, refused(fieldDevcontainerPath), err)
		})
	}
}

func documentName(i int) string { return fmt.Sprintf("source-%d.json", i) }

func loaderRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return root
}

func writeDocument(t *testing.T, root, path, doc string) {
	t.Helper()
	full := filepath.Join(root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
	require.NoError(t, os.WriteFile(full, []byte(doc), 0o600))
}

func TestLoaderChecksSymlinkContainment(t *testing.T) {
	for _, inside := range []bool{true, false} {
		root := loaderRoot(t)
		target := root
		if !inside {
			target = loaderRoot(t)
		}
		writeDocument(t, target, "parent.json", `{"image":"linked"}`)
		writeDocument(t, root, "devcontainer.json", `{"extends":"link.json"}`)
		require.NoError(
			t,
			os.Symlink(filepath.Join(target, "parent.json"), filepath.Join(root, "link.json")),
		)
		doc, err := load(root, "devcontainer.json")
		if inside {
			require.NoError(t, err)
			require.Equal(t, "linked", doc["image"])
		} else {
			require.Equal(t, refused(fieldExtends), err)
		}
	}
}
