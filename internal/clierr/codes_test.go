package clierr

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

var releasedUppercaseCodes = []string{
	"BUILD_FAILED_RECOVERABLE", "PANIC", "RATE_LIMITED", "UNKNOWN",
}

func declaredCodes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	var codes []string
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		require.NoError(t, err)
		ast.Inspect(parsed, func(node ast.Node) bool {
			spec, ok := node.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if kind, ok := spec.Type.(*ast.Ident); !ok || kind.Name != "Code" {
				return true
			}
			for _, value := range spec.Values {
				literal, ok := value.(*ast.BasicLit)
				require.True(t, ok, "%s: codes must be string literals", file)
				code, err := strconv.Unquote(literal.Value)
				require.NoError(t, err)
				codes = append(codes, code)
			}
			return true
		})
	}
	return codes
}

func TestNewCodesAreLowercase(t *testing.T) {
	codes := declaredCodes(t)
	require.Subset(t, codes, releasedUppercaseCodes)

	lowercase := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	for _, code := range codes {
		if !slices.Contains(releasedUppercaseCodes, code) {
			require.Regexp(t, lowercase, code, "new error codes are lowercase with underscores")
		}
	}
}
