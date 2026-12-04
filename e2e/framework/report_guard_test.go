package framework

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	redactPkgImport  = "github.com/devsy-org/devsy/internal/diagnosticredact"
	reportHelperFile = "framework/recordmask/record_masker.go"
	otherFile        = "tests/x.go"
	recordmaskImport = "github.com/devsy-org/devsy/e2e/framework/recordmask"
	originalReport   = "OriginalReportText"
	runenvReportFile = "framework/runenv/exec.go"
)

func TestOnlyRecordMaskerCallsDiagnosticredactRecord(t *testing.T) {
	root := os.DirFS("..")
	_, err := fs.Stat(root, runenvReportFile)
	require.NoError(t, err)
	var offenders []string
	err = fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		src, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		found, err := scanSource(path, string(src))
		offenders = append(offenders, found...)
		return err
	})
	require.NoError(t, err)
	require.Empty(
		t,
		offenders,
		"call recordmask.ReportText instead of diagnosticredact.Record; "+
			"dot imports of diagnosticredact are not allowed; "+
			"runenv.Redact must assign exactly one direct recordmask.OriginalReportText call",
	)
}

func scanSource(path, src string) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return nil, err
	}
	positions := originalReportRefs(path, file)
	if path != reportHelperFile {
		positions = append(positions, recordCalls(file)...)
	}
	var found []string
	for _, pos := range positions {
		found = append(found, fset.Position(pos).String())
	}
	return found, nil
}

func originalReportRefs(filename string, file *ast.File) []token.Pos {
	imports, blocked := recordmaskImports(file)
	local := file.Name.Name == "recordmask" && path.Dir(filename) == path.Dir(reportHelperFile)
	guard := originalReportGuard{filename: filename, imports: imports, local: local}
	if !guard.needsScan() {
		return blocked
	}
	ast.PreorderStack(file, nil, func(node ast.Node, parents []ast.Node) bool {
		if len(parents) > 0 && guard.rejects(node, parents) {
			blocked = append(blocked, node.Pos())
		}
		return true
	})
	if filename == runenvReportFile && guard.calls == 0 {
		blocked = append(blocked, file.Package)
	}
	return blocked
}

type originalReportGuard struct {
	filename string
	imports  map[string]bool
	local    bool
	calls    int
}

func (g *originalReportGuard) needsScan() bool {
	return len(g.imports) > 0 || g.local || g.filename == runenvReportFile
}

func (g *originalReportGuard) rejects(node ast.Node, parents []ast.Node) bool {
	canonical, imported := originalReportImport(node, g.imports)
	if !imported {
		return g.local && forbiddenBareOriginalReport(g.filename, node, parents[len(parents)-1])
	}
	if g.filename != runenvReportFile || !canonical || !intendedOriginalReportCall(node, parents) {
		return true
	}
	g.calls++
	return g.calls > 1
}

func recordmaskImports(file *ast.File) (map[string]bool, []token.Pos) {
	names := make(map[string]bool)
	var blocked []token.Pos
	for _, spec := range file.Imports {
		if imported, _ := strconv.Unquote(spec.Path.Value); imported != recordmaskImport {
			continue
		}
		switch {
		case spec.Name == nil:
			names["recordmask"] = true
		case spec.Name.Name == ".":
			blocked = append(blocked, spec.Pos())
		case spec.Name.Name != "_":
			names[spec.Name.Name] = false
		}
	}
	return names, blocked
}

func originalReportImport(node ast.Node, names map[string]bool) (canonical, imported bool) {
	sel, ok := node.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != originalReport {
		return false, false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false, false
	}
	canonical, imported = names[id.Name]
	return canonical, imported
}

func intendedOriginalReportCall(node ast.Node, parents []ast.Node) bool {
	if len(parents) != 5 || !isRedactBody(parents[1], parents[2]) {
		return false
	}
	call, ok := parents[4].(*ast.CallExpr)
	return ok && call.Fun == node && isOriginalReportAssignment(parents[3], call) &&
		len(call.Args) == 2 && namedIdent(call.Args[0], "redactor") && namedIdent(call.Args[1], "s")
}

func isRedactBody(node, body ast.Node) bool {
	decl, ok := node.(*ast.FuncDecl)
	return ok && decl.Name.Name == "Redact" && decl.Recv == nil && decl.Body == body
}

func isOriginalReportAssignment(node ast.Node, call *ast.CallExpr) bool {
	assign, ok := node.(*ast.AssignStmt)
	return ok && assign.Tok == token.ASSIGN && len(assign.Lhs) == 1 && len(assign.Rhs) == 1 &&
		assign.Rhs[0] == call && namedIdent(assign.Lhs[0], "s")
}

func namedIdent(node ast.Node, name string) bool {
	id, ok := node.(*ast.Ident)
	return ok && id.Name == name
}

func forbiddenBareOriginalReport(filename string, node, parent ast.Node) bool {
	id, ok := node.(*ast.Ident)
	if !ok || id.Name != originalReport {
		return false
	}
	decl, declaration := parent.(*ast.FuncDecl)
	return filename != reportHelperFile || !declaration || decl.Name != id || decl.Recv != nil
}

func TestRecordGuardScanSource(t *testing.T) {
	const header = "package x\n\nimport %s\"" + redactPkgImport + "\"\n\nfunc f() { %s }\n"
	cases := map[string]struct {
		path, imp, call string
		offending       bool
	}{
		"plain call":        {otherFile, "", "diagnosticredact.Record(nil, \"\")", true},
		"named alias call":  {otherFile, "dr ", "dr.Record(nil, \"\")", true},
		"dot import":        {otherFile, ". ", "Record(nil, \"\")", true},
		"unused dot import": {otherFile, ". ", "", true},
		"second alias": {
			otherFile,
			"a \"" + redactPkgImport + "\"\nimport b ",
			"b.Record(nil, \"\")",
			true,
		},
		"second dot import": {
			otherFile,
			"a \"" + redactPkgImport + "\"\nimport . ",
			"",
			true,
		},
		"blank import": {otherFile, "_ ", "", true},
		"environment record": {
			otherFile,
			"",
			"diagnosticredact.EnvironmentRecord(\"\")",
			true,
		},
		"record with environment": {
			otherFile,
			"",
			"diagnosticredact.RecordWithEnvironment(nil, \"\")",
			true,
		},
		"function value": {otherFile, "", "_ = diagnosticredact.Record", true},
		"stream allowed": {otherFile, "", "diagnosticredact.Stream(nil)", false},
		"allowed file": {
			reportHelperFile,
			"",
			"diagnosticredact.Record(nil, \"\")",
			false,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			found, err := scanSource(tc.path, fmt.Sprintf(header, tc.imp, tc.call))
			require.NoError(t, err)
			require.Equal(t, tc.offending, len(found) > 0, "%v", found)
		})
	}
}

func TestOriginalReportGuardScanSource(t *testing.T) {
	const runenv = "framework/runenv/exec.go"
	const recordmask = "github.com/devsy-org/devsy/e2e/framework/recordmask"
	const direct = "func Redact() { s = recordmask.OriginalReportText(redactor, s) }"
	const directDiagnostic = "func f() { diagnosticredact.Record(nil, \"\") }"
	const wrongFile = "framework/recordmask/second.go"
	for _, tc := range []struct {
		name, file, imp, body string
		rejected              bool
	}{
		{"direct allowed", runenv, "\"" + recordmask + "\"", direct, false},
		{"ordinary report", otherFile, "rm \"" + recordmask + "\"", "func f() { rm.ReportText(nil, \"\") }", false},
		{"second e2e caller", otherFile, "\"" + recordmask + "\"", direct, true},
		{"import alias", runenv, "rm \"" + recordmask + "\"", "func f() { rm.OriginalReportText(nil, \"\") }", true},
		{"function value", runenv, "\"" + recordmask + "\"", "var f = recordmask.OriginalReportText", true},
		{"dot import", otherFile, ". \"" + recordmask + "\"", "func f() { OriginalReportText(nil, \"\") }", true},
		{"direct diagnostic call", runenv, "\"" + redactPkgImport + "\"", directDiagnostic, true},
		{"same package", wrongFile, "", "func f() { OriginalReportText(nil, \"\") }", true},
		{"helper definition", reportHelperFile, "", "func OriginalReportText() {}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "package recordmask; "
			if tc.imp != "" {
				source = "package x; import " + tc.imp + "; "
			}
			found, err := scanSource(tc.file, source+tc.body)
			require.NoError(t, err)
			require.Equal(t, tc.rejected, len(found) != 0, "%v", found)
		})
	}
}

func TestOriginalReportGuardRequiresOneRedactCall(t *testing.T) {
	const header = "package runenv\nimport \"" + recordmaskImport + "\"\n"
	const call = "recordmask.OriginalReportText(redactor, s)"
	const assignment = "s = " + call
	const redact = "func Redact() { " + assignment + " }\n"
	for _, tc := range []struct {
		name, declarations string
		violations         int
	}{
		{"one call", redact, 0},
		{"missing call", "func Redact() {}", 1},
		{"second wrapper", redact + "func second() { " + call + " }", 1},
		{"method", redact + "type receiver struct{}; func (receiver) Redact() { " + call + " }", 1},
		{"package initializer", redact + "var report = " + call, 1},
		{"init", redact + "func init() { " + call + " }", 1},
		{"closure in Redact", "func Redact() { " + assignment + "; func() { " + assignment + " }() }", 1},
		{"displaced statement", "func Redact() { " + assignment + "; other = " + call + " }", 1},
		{"two calls", "func Redact() { " + assignment + "; " + assignment + " }", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			found, err := scanSource(runenvReportFile, header+tc.declarations)
			require.NoError(t, err)
			require.Len(t, found, tc.violations, "%v", found)
		})
	}
}

func redactImports(file *ast.File) (map[string]bool, []token.Pos) {
	names := make(map[string]bool)
	var found []token.Pos
	for _, spec := range file.Imports {
		if path, _ := strconv.Unquote(spec.Path.Value); path != redactPkgImport {
			continue
		}
		name := "diagnosticredact"
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "." || name == "_" {
			found = append(found, spec.Pos())
			continue
		}
		names[name] = true
	}
	return names, found
}

func recordCalls(file *ast.File) []token.Pos {
	names, calls := redactImports(file)
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name == "Stream" {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && names[id.Name] {
			calls = append(calls, sel.Pos())
		}
		return true
	})
	return calls
}
