package dependencies

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every import of a non-test file in this package. A new import fails the guard
// until a reviewer has checked that it cannot start a program, reach a network
// or read file content.
var allowedEffectImports = []string{
	"bytes",
	"context",
	"crypto/sha256",
	"embed",
	"encoding/hex",
	"encoding/json",
	"errors",
	"fmt",
	"github.com/blang/semver/v4",
	"golang.org/x/sys/windows",
	"golang.org/x/text/unicode/norm",
	"io",
	"io/fs",
	"maps",
	"net/url",
	"os",
	"path",
	"path/filepath",
	"reflect",
	"regexp",
	"runtime",
	"slices",
	"strings",
	"syscall",
	"time",
	"unicode",
	"unicode/utf16",
	"unicode/utf8",
	"unsafe",
}

// For packages that reach the file system, the system call interface or the
// runtime, only the names used today are allowed.
var allowedEffectSelectors = map[string][]string{
	"os": {
		"File", "FileInfo", "Lstat", "ModeSymlink", "NewFile", "O_RDONLY",
		"OpenFile", "PathError", "Readlink", "SameFile",
	},
	"syscall": {
		"EINVAL", "ELOOP", "ENOENT", "ENOTDIR", "Errno", "O_NOCTTY", "O_NOFOLLOW",
		"O_NONBLOCK", "Win32FileAttributeData",
	},
	"golang.org/x/sys/windows": {
		"CloseHandle", "ERROR_ACCESS_DENIED", "ERROR_FILE_NOT_FOUND", "ERROR_PATH_NOT_FOUND",
		"FILE_ATTRIBUTE_REPARSE_POINT", "FILE_OPEN",
		"FILE_OPEN_NO_RECALL", "FILE_OPEN_REPARSE_POINT", "FILE_READ_ATTRIBUTES",
		"FILE_SHARE_DELETE", "FILE_SHARE_READ", "FILE_SHARE_WRITE",
		"FILE_SYNCHRONOUS_IO_NONALERT", "GetFinalPathNameByHandle", "Handle", "IO_STATUS_BLOCK",
		"NTStatus",
		"NewNTUnicodeString", "NtCreateFile", "OBJECT_ATTRIBUTES", "OBJ_CASE_INSENSITIVE",
		"QueryDosDevice", "STATUS_NOT_A_DIRECTORY", "SYNCHRONIZE", "UTF16PtrFromString",
		"UTF16ToString",
	},
	"io/fs":                          {"ErrNotExist", "ErrPermission", "FileInfo"},
	"golang.org/x/text/unicode/norm": {"NFC", "NFKC"},
	"io":                             {"EOF"},
	"fmt":                            {"Errorf"},
	"bytes":                          {"NewReader"},
	"reflect":                        {"Pointer", "Slice", "Struct", "Type", "TypeFor"},
	"encoding/json":                  {"Decoder", "Delim", "Marshal", "NewDecoder"},
	"path/filepath":                  {"Clean", "Dir", "IsAbs", "Join", "Separator", "SplitList"},
	"runtime":                        {"GOARCH", "GOOS"},
	"unsafe":                         {"Sizeof"},
}

// A reader built over a file would read its content, so the helpers that wrap
// a reader may appear only in the function that decodes the embedded catalog.
// A scope is the file name and the declaration that holds the call.
var allowedEffectScopes = map[string][]string{
	"encoding/json.NewDecoder": {"catalog.go:decodeCatalog"},
	"bytes.NewReader":          {"catalog.go:decodeCatalog"},
}

// Method names that read or change file content, or that call a method by name. They are refused on any
// receiver, because a file value carries no package name to match.
var forbiddenEffectMethods = []string{
	"Read", "ReadAt", "ReadFrom", "ReadDir", "Readdir", "Readdirnames", "Write",
	"WriteAt", "WriteString", "WriteTo", "Truncate", "Chmod", "Chown", "Seek", "Sync",
	"Method", "MethodByName", "Call", "CallSlice",
}

// The guard is lexical. It sees the imports and selectors written in this
// package, not what a dependency does, so the allowed lists above are the
// reviewed surface: whatever is not listed fails until it is reviewed.
func TestPackageNeverStartsAProgramOrDialsANetwork(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments)
		require.NoError(t, err)
		require.Empty(t, effectViolations(name, file), name)
	}
	require.Greater(t, checked, 10)
}

func TestTheEffectGuardRefusesWhatItDoesNotAllow(t *testing.T) {
	for name, test := range map[string]struct{ source, want string }{
		"tls":   {"import \"crypto/tls\"\nvar _ = tls.Config{}", "imports crypto/tls"},
		"x net": {"import _ \"golang.org/x/net/http2\"", "imports golang.org/x/net/http2"},
		"wrapper": {
			"import _ \"github.com/devsy-org/devsy/pkg/command\"",
			"imports github.com/devsy-org/devsy/pkg/command",
		},
		"ioutil":     {"import _ \"io/ioutil\"", "imports io/ioutil"},
		"exec":       {"import _ \"os/exec\"", "imports os/exec"},
		"unix":       {"import _ \"golang.org/x/sys/unix\"", "imports golang.org/x/sys/unix"},
		"cgo":        {"import \"C\"", "imports C"},
		"dot import": {"import . \"strings\"", "dot-imports strings"},
		"alias socket": {
			"import sc \"syscall\"\nvar _ = sc.Socket", "uses syscall.Socket",
		},
		"connect":   {"import \"syscall\"\nvar _ = syscall.Connect", "uses syscall.Connect"},
		"syscall15": {"import \"syscall\"\nvar _ = syscall.Syscall15", "uses syscall.Syscall15"},
		"fork exec": {"import \"syscall\"\nvar _ = syscall.ForkExec", "uses syscall.ForkExec"},
		"lazy dll": {
			"import \"golang.org/x/sys/windows\"\nvar _ = windows.NewLazySystemDLL",
			"uses golang.org/x/sys/windows.NewLazySystemDLL",
		},
		"write file": {"import \"os\"\nvar _ = os.WriteFile", "uses os.WriteFile"},
		"read file":  {"import \"os\"\nvar _ = os.ReadFile", "uses os.ReadFile"},
		"open":       {"import \"os\"\nvar _ = os.Open", "uses os.Open"},
		"walk":       {"import \"path/filepath\"\nvar _ = filepath.WalkDir", "uses path/filepath.WalkDir"},
		"file read": {
			"import \"os\"\nfunc f(h *os.File) { _, _ = h.Read(nil) }", "calls method Read",
		},
		"linkname": {
			"import _ \"unsafe\"\n//go:linkname f runtime.nanotime\nfunc f() int64", "go:linkname",
		},
	} {
		file, err := parser.ParseFile(
			token.NewFileSet(), "snippet.go", "package snippet\n"+test.source, parser.ParseComments,
		)
		require.NoError(t, err, name)

		require.Contains(
			t,
			strings.Join(effectViolations("snippet.go", file), "\n"),
			test.want,
			name,
		)
	}
}

func TestTheEffectGuardAcceptsTheReviewedSurface(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "snippet.go", `package snippet

import (
	"os"
	"strings"
	"syscall"
	"golang.org/x/sys/windows"
)

const flags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_NOCTTY

var _, _ = os.OpenFile("x", flags, 0)
var _, _ = os.OpenFile("x", (os.O_RDONLY | syscall.O_NOCTTY), 0)
var _ = []any{os.Lstat, os.O_RDONLY, strings.ToLower, windows.NtCreateFile}
`, parser.ParseComments)
	require.NoError(t, err)

	require.Empty(t, effectViolations("snippet.go", file))
}

func effectViolations(name string, file *ast.File) []string {
	paths := make(map[string]string, len(file.Imports))
	var found []string
	for _, imported := range file.Imports {
		importPath, err := strconv.Unquote(imported.Path.Value)
		if err != nil {
			return []string{fmt.Sprintf("%s has an unreadable import", name)}
		}
		paths[importLocalName(imported, importPath)] = importPath
		found = append(found, importViolations(name, imported, importPath)...)
	}
	for _, declaration := range file.Decls {
		scope := declarationScope(name, declaration)
		ast.Inspect(declaration, func(node ast.Node) bool {
			if selector, ok := node.(*ast.SelectorExpr); ok {
				found = append(found, selectorViolations(name, scope, selector, paths)...)
			}
			return true
		})
	}
	found = append(found, openFlagViolations(name, file, paths)...)
	return append(found, linknameViolations(name, file)...)
}

func importLocalName(imported *ast.ImportSpec, importPath string) string {
	if imported.Name != nil {
		return imported.Name.Name
	}
	return path.Base(importPath)
}

func importViolations(name string, imported *ast.ImportSpec, importPath string) []string {
	var found []string
	if imported.Name != nil && imported.Name.Name == "." {
		found = append(found, fmt.Sprintf("%s dot-imports %s", name, importPath))
	}
	if !slices.Contains(allowedEffectImports, importPath) {
		found = append(found, fmt.Sprintf("%s imports %s", name, importPath))
	}
	return found
}

func declarationScope(name string, declaration ast.Decl) string {
	scope := filepath.Base(name) + ":"
	if function, ok := declaration.(*ast.FuncDecl); ok {
		if function.Recv != nil {
			scope += "(method)"
		}
		scope += function.Name.Name
	}
	return scope
}

func selectorViolations(
	name, scope string,
	selector *ast.SelectorExpr,
	paths map[string]string,
) []string {
	var found []string
	if slices.Contains(forbiddenEffectMethods, selector.Sel.Name) {
		found = append(found, fmt.Sprintf("%s calls method %s", name, selector.Sel.Name))
	}
	if pkg, ok := selector.X.(*ast.Ident); ok {
		found = append(
			found,
			restrictedSelectorViolations(name, scope, paths[pkg.Name], selector.Sel.Name)...)
	}
	return found
}

func restrictedSelectorViolations(name, scope, importPath, selected string) []string {
	var found []string
	if allowed, restricted := allowedEffectSelectors[importPath]; restricted &&
		!slices.Contains(allowed, selected) {
		found = append(found, fmt.Sprintf("%s uses %s.%s", name, importPath, selected))
	}
	if scopes, restricted := allowedEffectScopes[importPath+"."+selected]; restricted &&
		!slices.Contains(scopes, scope) {
		found = append(found, fmt.Sprintf(
			"%s uses %s.%s outside its reviewed function", name, importPath, selected,
		))
	}
	return found
}

func linknameViolations(name string, file *ast.File) []string {
	var found []string
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if strings.Contains(comment.Text, "go:linkname") {
				found = append(found, fmt.Sprintf("%s uses go:linkname", name))
			}
		}
	}
	return found
}
