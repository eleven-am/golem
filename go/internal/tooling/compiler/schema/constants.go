package schema

import (
	"context"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"

	"github.com/eleven-am/golem/go/internal/tooling/compiler/load"
	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
	"golang.org/x/tools/go/packages"
)

// packageConstantScope resolves package declarations needed by constants
// before generated application types and functions are available.
func packageConstantScope(pkg *load.Package, imports types.Importer) *types.Scope {
	files := make([]*ast.File, 0, len(pkg.Files))
	for _, source := range pkg.Files {
		file := *source.AST
		file.Decls = nil
		if imports == nil {
			file.Imports = nil
		}
		for _, raw := range source.AST.Decls {
			declaration, ok := raw.(*ast.GenDecl)
			if ok && (declaration.Tok == token.CONST || declaration.Tok == token.TYPE || imports != nil && declaration.Tok == token.IMPORT) {
				file.Decls = append(file.Decls, declaration)
			}
		}
		files = append(files, &file)
	}
	config := types.Config{Importer: imports, DisableUnusedImportCheck: true, Error: func(error) {}}
	checked, _ := config.Check(pkg.ImportPath, pkg.FileSet, files, nil)
	if checked == nil {
		return types.NewScope(nil, token.NoPos, token.NoPos, "")
	}
	return checked.Scope()
}

func stringConstant(scope *types.Scope, name string) (string, bool) {
	value, ok := scope.Lookup(name).(*types.Const)
	if !ok || value.Val().Kind() != constant.String || !types.AssignableTo(value.Type(), types.Typ[types.String]) {
		return "", false
	}
	return constant.StringVal(value.Val()), true
}

// packageConstantImports supplies Go export data only when a schema constant
// could not be resolved locally. The schema package itself is never loaded for
// types here because its generated declarations might not exist yet.
func packageConstantImports(ctx context.Context, pkg *load.Package) types.Importer {
	imports := constantImports{}
	paths := map[string]bool{}
	for _, file := range pkg.Files {
		for _, declaration := range file.AST.Imports {
			if declaration.Name == nil || declaration.Name.Name != "_" {
				path := unquoteString(declaration.Path.Value)
				if path != "" && path != "C" && path != pkg.ImportPath {
					paths[path] = true
				}
			}
		}
	}
	if len(paths) == 0 {
		return imports
	}
	patterns := make([]string, 0, len(paths))
	for path := range paths {
		patterns = append(patterns, path)
	}
	slices.Sort(patterns)
	environment, err := gotoolchain.PinnedEnvironment(nil)
	if err != nil {
		return imports
	}
	loaded, err := packages.Load(&packages.Config{
		Context: ctx, Dir: pkg.Dir, Env: environment, Mode: packages.NeedName | packages.NeedTypes,
	}, patterns...)
	if err == nil {
		for _, dependency := range loaded {
			if dependency.Types != nil {
				imports[dependency.Types.Path()] = dependency.Types
			}
		}
	}
	return imports
}

type constantImports map[string]*types.Package

func (imports constantImports) Import(path string) (*types.Package, error) {
	if dependency := imports[path]; dependency != nil {
		return dependency, nil
	}
	return nil, fmt.Errorf("constant import %q has no Go type data", path)
}
