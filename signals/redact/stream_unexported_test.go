package redact

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	streamFile = "stream.go"
	otherFile  = "other.go"
)

// streamOwned always names what only stream.go may mention. Names declared at
// the top level of stream.go, and its methods on other types, join the set.
// A reference elsewhere in non-test code, whatever its shape (a variable, a
// function value, an interface result, a type parameter constraint), could
// hand the stream out.
var streamOwned = []string{"chunkStream", "newCheckedStream", "openStream", "errStreamValues"}

// streamPackageVars are the only package-level variables stream.go may hold. An
// initializer could otherwise store a constructor where a sibling file reads it.
var streamPackageVars = map[string]bool{"errStreamValues": true}

// boundaryViolations checks the non-test sources of the package, by file name,
// and keeps the chunk stream internal: no other file mentions its names, and
// stream.go declares nothing exported except methods on the stream itself and
// runs nothing at init.
func boundaryViolations(t *testing.T, sources map[string]string) []string {
	t.Helper()
	files := make(map[string]*ast.File, len(sources))
	for name, source := range sources {
		file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = file
	}
	owned := ownedNames(files[streamFile])
	var found []string
	for name, file := range files {
		found = append(found, linkerEscapes(name, file)...)
		if name == streamFile {
			found = append(found, ownerViolations(name, file)...)
			continue
		}
		found = append(found, mentionsOwned(name, file, owned)...)
	}
	return found
}

func ownedNames(stream *ast.File) map[string]bool {
	owned := make(map[string]bool)
	for _, name := range streamOwned {
		owned[name] = true
	}
	if stream == nil {
		return owned
	}
	local := make(map[string]bool)
	for _, decl := range stream.Decls {
		for _, name := range declaredNames(decl) {
			local[name] = true
			owned[name] = true
		}
	}
	for _, name := range foreignMethods(stream, local) {
		owned[name] = true
	}
	return owned
}

// foreignMethods lists the methods stream.go adds to types it does not declare.
func foreignMethods(stream *ast.File, local map[string]bool) []string {
	var names []string
	for _, decl := range stream.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv != nil && !local[receiverName(fn)] {
			names = append(names, fn.Name.Name)
		}
	}
	return names
}

// declaredNames lists the top-level names a declaration introduces, not
// methods or constants: a constant hands out no stream.
func declaredNames(decl ast.Decl) []string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil {
			return []string{d.Name.Name}
		}
	case *ast.GenDecl:
		if d.Tok != token.CONST {
			return specNames(d, false)
		}
	}
	return nil
}

func specNames(decl *ast.GenDecl, exportedOnly bool) []string {
	var names []string
	for _, spec := range decl.Specs {
		switch s := spec.(type) {
		case *ast.TypeSpec:
			names = appendName(names, s.Name, exportedOnly)
		case *ast.ValueSpec:
			for _, id := range s.Names {
				names = appendName(names, id, exportedOnly)
			}
		}
	}
	return names
}

func appendName(names []string, id *ast.Ident, exportedOnly bool) []string {
	if exportedOnly && !id.IsExported() {
		return names
	}
	return append(names, id.Name)
}

func receiverName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) != 1 {
		return ""
	}
	expr := d.Recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func mentionsOwned(name string, file *ast.File, owned map[string]bool) []string {
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && owned[id.Name] {
			found = append(found, name+": mentions "+id.Name)
		}
		return true
	})
	return found
}

// linkerEscapes rejects the routes that skip the type checker: a linkname
// directive and the unsafe package.
func linkerEscapes(name string, file *ast.File) []string {
	var found []string
	for _, spec := range file.Imports {
		if spec.Path.Value == `"unsafe"` {
			found = append(found, name+": imports unsafe")
		}
	}
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if strings.Contains(comment.Text, "go:linkname") {
				found = append(found, name+": has a linkname directive")
			}
		}
	}
	return found
}

func ownerViolations(name string, file *ast.File) []string {
	var found []string
	for _, decl := range file.Decls {
		found = append(found, ownerDeclViolations(name, decl)...)
	}
	return found
}

func ownerDeclViolations(name string, decl ast.Decl) []string {
	var found []string
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil && d.Name.Name == "init" {
			found = append(found, name+": runs init")
		}
		if d.Name.IsExported() && receiverName(d) != "chunkStream" {
			found = append(found, name+": declares "+d.Name.Name)
		}
	case *ast.GenDecl:
		for _, declared := range specNames(d, true) {
			found = append(found, name+": declares "+declared)
		}
		found = append(found, strayVars(name, d)...)
	}
	return found
}

func strayVars(name string, decl *ast.GenDecl) []string {
	var found []string
	if decl.Tok != token.VAR {
		return nil
	}
	for _, declared := range specNames(decl, false) {
		if !streamPackageVars[declared] {
			found = append(found, name+": holds package variable "+declared)
		}
	}
	return found
}

func packageSources(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sources := make(map[string]string)
	assembly, err := filepath.Glob("*.[sSc]")
	if err != nil || len(assembly) != 0 {
		t.Fatalf("non-Go sources %v (%v): a linkname could pair with them", assembly, err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := fs.ReadFile(os.DirFS("."), path)
		if err != nil {
			t.Fatal(err)
		}
		sources[path] = string(data)
	}
	return sources
}

// TestNoExportedNameReachesTheChunkStream keeps the chunk stream internal until
// its stages read the original bytes.
func TestNoExportedNameReachesTheChunkStream(t *testing.T) {
	t.Parallel()
	if found := boundaryViolations(t, packageSources(t)); len(found) != 0 {
		t.Fatalf("the chunk stream is reachable: %v", found)
	}
}

func TestStreamBoundaryCheckCatchesEveryShapeOfExposure(t *testing.T) {
	t.Parallel()
	const header = "package redact\n"
	type mutant struct{ name, file, body string }
	mutants := []mutant{
		{"alias", otherFile, "type Open = chunkStream"},
		{"variable", otherFile, "var Open = openStream(nil)"},
		{"function value", otherFile, "var Factory = newCheckedStream"},
		{
			"interface result", otherFile,
			"func Open() interface{ Flush() string } { return openStream(nil) }",
		},
		{"constraint", otherFile, "type Box[T interface{ *chunkStream }] struct{}"},
		{"result", otherFile, "func Open() *chunkStream { return nil }"},
		{"embedded", otherFile, "type Box struct{ chunkStream }"},
		{"error value", otherFile, "var Err = errStreamValues"},
		{"exported function in owner", streamFile, "func Open() any { return openStream(nil) }"},
		{"exported var in owner", streamFile, "var Open = 1"},
		{"exported type in owner", streamFile, "type Open struct{}"},
		{"method on another type", streamFile, "func (r *Redactor) Open() {}"},
		{
			"init in owner", streamFile,
			"func init() { hook = func() any { return openStream(nil) } }",
		},
		{"package variable in owner", streamFile, "var hook func() any"},
		{"linkname", otherFile, "//go:linkname Open redact.openStream\nfunc Open()"},
		{"unsafe", otherFile, "import \"unsafe\"\nvar _ unsafe.Pointer"},
	}
	for _, m := range mutants {
		const owner = header + "type chunkStream struct{}"
		sources := map[string]string{streamFile: owner, m.file: header + m.body}
		if m.file == streamFile {
			sources[streamFile] = owner + "\n" + m.body
		}
		if found := boundaryViolations(t, sources); len(found) == 0 {
			t.Errorf("%s: the boundary check passed an exposure", m.name)
		}
	}
}

func TestStreamBoundaryAllowsAPrivateStream(t *testing.T) {
	t.Parallel()
	const header = "package redact\n"
	allowed := map[string]string{
		streamFile: header + "var errStreamValues = nil\ntype chunkStream struct{}\n" +
			"func (s *chunkStream) Flush() string { return \"\" }\n" +
			"func openStream() *chunkStream { return nil }\n" +
			"func (r *Redactor) streamSafe() *Redactor { return r }",
		otherFile: header + "func Public() string { return \"\" }",
	}
	if found := boundaryViolations(t, allowed); len(found) != 0 {
		t.Errorf("the boundary check refused a private stream: %v", found)
	}
}

func TestStreamBoundaryFlagsACallOfAMintingMethod(t *testing.T) {
	t.Parallel()
	const header = "package redact\n"
	sources := map[string]string{
		streamFile: header + "type chunkStream struct{}\nfunc (r *Redactor) mint() *chunkStream { return nil }",
		otherFile:  header + "func Open(r *Redactor) any { return r.mint() }",
	}
	found := boundaryViolations(t, sources)
	for _, entry := range found {
		if strings.Contains(entry, "other.go: mentions mint") {
			return
		}
	}
	t.Errorf("a call of a stream-minting method went unflagged: %v", found)
}
