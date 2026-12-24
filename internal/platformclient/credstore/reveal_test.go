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

const storePkgPath = `"github.com/devsy-org/devsy/internal/platformclient/credstore"`

// revealers are the functions that may turn a stored token or gateway URL back
// into text: the code that sends the token to the gateway and the code that
// writes the store. Another caller needs a review, then a line here.
var revealers = []string{
	"cmd/login/login.go:revokePrevious",
	"cmd/logout/logout.go:revoke",
	"internal/platformclient/credstore/redact.go:Equal",
	"internal/platformclient/credstore/redact.go:IsZero",
	"internal/platformclient/credstore/redact.go:String",
	"internal/platformclient/credstore/wire.go:wire",
}

func TestOnlyTheClientAndTheStoreRevealACredential(t *testing.T) {
	root, err := filepath.Abs("../../..")
	require.NoError(t, err)

	var found []string
	for _, dir := range []string{"cmd", "internal", "pkg"} {
		walk := func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !isProductionGo(path) {
				return err
			}
			rel, relErr := filepath.Rel(root, path)
			require.NoError(t, relErr)
			for _, fn := range revealingFuncs(t, path, filepath.ToSlash(rel)) {
				found = append(found, filepath.ToSlash(rel)+":"+fn)
			}
			return nil
		}
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), walk))
	}
	slices.Sort(found)

	require.Equal(t, revealers, slices.Compact(found))
}

func isProductionGo(path string) bool {
	return strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
}

// revealingFuncs returns the functions of a file that call Reveal. A file that
// sits in credstore or imports it is checked for every Reveal call. Any other
// file is checked for a Reveal on a field named Token or GatewayURL, which
// catches a credential that reaches it through a helper in its own package.
func revealingFuncs(t *testing.T, path, rel string) []string {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	require.NoError(t, err)

	inScope := strings.HasPrefix(rel, "internal/platformclient/credstore/")
	for _, spec := range file.Imports {
		inScope = inScope || spec.Path.Value == storePkgPath
	}
	var funcs []string
	for _, decl := range file.Decls {
		if callsReveal(decl, inScope) {
			funcs = append(funcs, declName(decl))
		}
	}
	return funcs
}

// declName names a function, or stands for every package level variable.
func declName(decl ast.Decl) string {
	if fn, ok := decl.(*ast.FuncDecl); ok {
		return fn.Name.Name
	}
	return "<package level>"
}

func callsReveal(decl ast.Decl, inScope bool) bool {
	called := false
	ast.Inspect(decl, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "Reveal" && (inScope || isCredentialField(sel.X)) {
			called = true
		}
		return true
	})
	return called
}

func isCredentialField(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "Token" || sel.Sel.Name == "GatewayURL")
}
