package credstore

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const storePkgPath = `"github.com/devsy-org/devsy/pkg/platformclient/credstore"`

// revealers are the files that may turn a stored token or gateway URL back into
// text: the code that sends the token to the gateway and the code that writes
// the store. Another caller needs a review, then a line here.
var revealers = []string{
	"cmd/login/login.go",
	"cmd/logout/logout.go",
	"pkg/platformclient/credstore/redact.go",
	"pkg/platformclient/credstore/wire.go",
}

func TestOnlyTheClientAndTheStoreRevealACredential(t *testing.T) {
	root, err := filepath.Abs("../../..")
	require.NoError(t, err)

	var found []string
	for _, dir := range []string{"cmd", "pkg"} {
		require.NoError(
			t,
			filepath.WalkDir(
				filepath.Join(root, dir),
				func(path string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() || !isProductionGo(path) {
						return err
					}
					rel, relErr := filepath.Rel(root, path)
					require.NoError(t, relErr)
					if callsReveal(t, path, filepath.ToSlash(filepath.Dir(rel))) {
						found = append(found, filepath.ToSlash(rel))
					}
					return nil
				},
			),
		)
	}
	slices.Sort(found)

	require.Equal(t, revealers, found)
}

func isProductionGo(path string) bool {
	return strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
}

// callsReveal reports whether the file calls a Reveal method and either sits in
// the credstore package or imports it.
func callsReveal(t *testing.T, path, dir string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	require.NoError(t, err)

	inScope := dir == "pkg/platformclient/credstore"
	for _, spec := range file.Imports {
		inScope = inScope || spec.Path.Value == storePkgPath
	}
	if !inScope {
		return false
	}
	called := false
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Reveal" {
			called = true
		}
		return true
	})
	return called
}
