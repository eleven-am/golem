package schema

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"github.com/eleven-am/golem/go/internal/tooling/compiler/load"
)

// packageConstantScope resolves package declarations needed by constants
// before generated application types and functions are available.
func packageConstantScope(pkg *load.Package) *types.Scope {
	files := make([]*ast.File, 0, len(pkg.Files))
	for _, source := range pkg.Files {
		file := *source.AST
		file.Decls = nil
		file.Imports = nil
		for _, raw := range source.AST.Decls {
			if declaration, ok := raw.(*ast.GenDecl); ok && (declaration.Tok == token.CONST || declaration.Tok == token.TYPE) {
				file.Decls = append(file.Decls, declaration)
			}
		}
		files = append(files, &file)
	}
	config := types.Config{Error: func(error) {}}
	checked, _ := config.Check(pkg.ImportPath, pkg.FileSet, files, nil)
	return checked.Scope()
}

func stringConstant(scope *types.Scope, name string) (string, bool) {
	value, ok := scope.Lookup(name).(*types.Const)
	if !ok || value.Val().Kind() != constant.String || !types.AssignableTo(value.Type(), types.Typ[types.String]) {
		return "", false
	}
	return constant.StringVal(value.Val()), true
}
