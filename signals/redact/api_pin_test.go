package redact

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// apiDeclarations is every exported name the package declares: top-level
// functions, types, constants and variables, exported methods as
// Type.Method and exported struct fields as Type.Field. Test files are not read.
func apiDeclarations(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	var names []string
	for filename, source := range packageSources(t) {
		file, err := parser.ParseFile(fset, filename, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			names = append(names, declNames(decl)...)
		}
	}
	slices.Sort(names)
	return names
}

func declNames(decl ast.Decl) []string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if name := funcName(d); name != "" {
			return []string{name}
		}
	case *ast.GenDecl:
		var names []string
		for _, spec := range d.Specs {
			names = append(names, apiSpecNames(spec)...)
		}
		return names
	}
	return nil
}

// funcName is the pinned name of an exported function or of a method of an
// exported type, and empty for anything else.
func funcName(d *ast.FuncDecl) string {
	if !d.Name.IsExported() {
		return ""
	}
	if d.Recv == nil {
		return d.Name.Name
	}
	if recv := receiverName(d); ast.IsExported(recv) {
		return recv + "." + d.Name.Name
	}
	return ""
}

// fieldNames are the exported fields of a struct type as Type.Field.
func fieldNames(spec *ast.TypeSpec) []string {
	st, ok := spec.Type.(*ast.StructType)
	if !ok {
		return nil
	}
	var names []string
	for _, field := range st.Fields.List {
		for _, name := range field.Names {
			if name.IsExported() {
				names = append(names, spec.Name.Name+"."+name.Name)
			}
		}
	}
	return names
}

func apiSpecNames(spec ast.Spec) []string {
	var names []string
	switch s := spec.(type) {
	case *ast.TypeSpec:
		if s.Name.IsExported() {
			names = append(names, s.Name.Name)
			names = append(names, fieldNames(s)...)
		}
	case *ast.ValueSpec:
		for _, name := range s.Names {
			if name.IsExported() {
				names = append(names, name.Name)
			}
		}
	}
	return names
}

// The exported API is pinned. A change to it fails here and is made on
// purpose: add the name below in the same commit as the declaration.
func TestExportedAPIIsPinned(t *testing.T) {
	t.Parallel()
	want := []string{
		"Combine",
		"FindTokens",
		"FromEntries",
		"IsCredentialKey",
		"New",
		"NewHandler",
		"Options",
		"Options.Environment",
		"Options.Mask",
		"Options.Values",
		"Redactor",
		"Redactor.ContainsValue",
		"Redactor.Mask",
		"Redactor.Redact",
		"Redactor.RedactField",
		"Redactor.SanitizeJSON",
		"TokenMatch",
		"TokenMatch.End",
		"TokenMatch.Start",
	}
	got := apiDeclarations(t)
	if !slices.Equal(got, want) {
		t.Fatalf("exported declarations changed\n got: %q\nwant: %q", got, want)
	}
}
