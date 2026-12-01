package dependencies

import (
	"go/ast"
	"go/token"
	"slices"
)

const maxFlagConstantDepth = 4

// The only open flags in use: read only, no symlink, no blocking, no terminal.
var allowedOpenFlags = []string{
	"os.O_RDONLY", "syscall.O_NOFOLLOW", "syscall.O_NONBLOCK", "syscall.O_NOCTTY",
}

// Every os.OpenFile must be a direct call whose flags are a union of the
// allowed flags, written out or named by a constant of the same file. A
// reference that is not a call could open a file with other flags.
func openFlagViolations(name string, file *ast.File, paths map[string]string) []string {
	constants := fileConstants(file)
	var found []string
	references, calls := 0, 0
	ast.Inspect(file, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok &&
			isPackageSelector(selector, paths, "os", "OpenFile") {
			references++
		}
		if call, ok := node.(*ast.CallExpr); ok && isOpenFileCall(call, paths) {
			calls++
			if !reviewedOpenFlags(call, constants, paths) {
				found = append(found, name+" opens a file with flags outside the reviewed set")
			}
		}
		return true
	})
	if references != calls {
		found = append(found, name+" uses os.OpenFile other than as a call")
	}
	return found
}

func isOpenFileCall(call *ast.CallExpr, paths map[string]string) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	return ok && isPackageSelector(selector, paths, "os", "OpenFile")
}

func reviewedOpenFlags(
	call *ast.CallExpr,
	constants map[string]ast.Expr,
	paths map[string]string,
) bool {
	return len(call.Args) == 3 && allowedOpenFlag(call.Args[1], constants, paths, 0)
}

func isPackageSelector(
	selector *ast.SelectorExpr,
	paths map[string]string,
	pkg, selected string,
) bool {
	ident, ok := selector.X.(*ast.Ident)
	return ok && paths[ident.Name] == pkg && selector.Sel.Name == selected
}

// A constant counts only while nothing in the file declares the same name as a
// parameter, result, receiver or local, because that name could hide it.
func fileConstants(file *ast.File) map[string]ast.Expr {
	hidden := localNames(file)
	constants := map[string]ast.Expr{}
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.CONST {
			continue
		}
		for _, spec := range general.Specs {
			addFlagConstants(spec.(*ast.ValueSpec), hidden, constants)
		}
	}
	return constants
}

func addFlagConstants(value *ast.ValueSpec, hidden map[string]bool, constants map[string]ast.Expr) {
	if len(value.Values) != len(value.Names) {
		return
	}
	for i, constant := range value.Names {
		if !hidden[constant.Name] {
			constants[constant.Name] = value.Values[i]
		}
	}
}

func allowedOpenFlag(
	expression ast.Expr,
	constants map[string]ast.Expr,
	paths map[string]string,
	depth int,
) bool {
	switch expression := expression.(type) {
	case *ast.BinaryExpr:
		return expression.Op == token.OR &&
			allowedOpenFlag(expression.X, constants, paths, depth) &&
			allowedOpenFlag(expression.Y, constants, paths, depth)
	case *ast.ParenExpr:
		return allowedOpenFlag(expression.X, constants, paths, depth)
	case *ast.SelectorExpr:
		return allowedFlagSelector(expression, paths)
	case *ast.Ident:
		return allowedFlagConstant(expression, constants, paths, depth)
	}
	return false
}

func allowedFlagConstant(
	name *ast.Ident,
	constants map[string]ast.Expr,
	paths map[string]string,
	depth int,
) bool {
	value, found := constants[name.Name]
	return found && depth < maxFlagConstantDepth &&
		allowedOpenFlag(value, constants, paths, depth+1)
}

func allowedFlagSelector(selector *ast.SelectorExpr, paths map[string]string) bool {
	pkg, ok := selector.X.(*ast.Ident)
	return ok && slices.Contains(allowedOpenFlags, paths[pkg.Name]+"."+selector.Sel.Name)
}

func localNames(file *ast.File) map[string]bool {
	names := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		collectLocalNames(names, node)
		return true
	})
	return names
}

func collectLocalNames(names map[string]bool, node ast.Node) {
	switch node := node.(type) {
	case *ast.FuncDecl:
		addFieldNames(names, node.Recv)
	case *ast.FuncType:
		addFieldNames(names, node.Params)
		addFieldNames(names, node.Results)
	case *ast.AssignStmt:
		addDefinedNames(names, node.Tok, node.Lhs)
	case *ast.RangeStmt:
		addDefinedNames(names, node.Tok, []ast.Expr{node.Key, node.Value})
	case *ast.DeclStmt:
		addDeclaredNames(names, node.Decl)
	}
}

func addFieldNames(names map[string]bool, list *ast.FieldList) {
	if list == nil {
		return
	}
	for _, field := range list.List {
		for _, name := range field.Names {
			names[name.Name] = true
		}
	}
}

func addDefinedNames(names map[string]bool, tok token.Token, targets []ast.Expr) {
	if tok != token.DEFINE {
		return
	}
	for _, target := range targets {
		if ident, ok := target.(*ast.Ident); ok {
			names[ident.Name] = true
		}
	}
}

func addDeclaredNames(names map[string]bool, declaration ast.Decl) {
	general, ok := declaration.(*ast.GenDecl)
	if !ok {
		return
	}
	for _, spec := range general.Specs {
		if value, ok := spec.(*ast.ValueSpec); ok {
			for _, name := range value.Names {
				names[name.Name] = true
			}
		}
	}
}
