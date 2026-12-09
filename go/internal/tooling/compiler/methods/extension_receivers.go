package methods

import (
	"go/ast"
	"go/types"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func collectExtensionReceivers(config Config, loaded loaded) (map[ir.GoNamedTypeIR]bool, []ir.Diagnostic) {
	receivers := map[ir.GoNamedTypeIR]bool{}
	pkg := loaded.packages[config.Compilation.Model.Schema.PackagePath]
	if pkg == nil {
		return receivers, nil
	}
	vocab, _ := buildVocabulary(pkg, config.GolemImportPath)
	entry := &interpreter{config: config, pkg: pkg, vocab: vocab}
	for _, file := range pkg.Syntax {
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Recv != nil || function.Name.Name != "DefineGraphQL" || function.Body == nil {
				continue
			}
			declared, _ := pkg.TypesInfo.Defs[function.Name].(*types.Func)
			var parameter *types.Var
			if declared != nil {
				if signature, ok := declared.Type().(*types.Signature); ok && signature.Params().Len() == 1 {
					parameter = signature.Params().At(0)
				}
			}
			for _, statement := range function.Body.List {
				expression, ok := statement.(*ast.ExprStmt)
				if !ok {
					continue
				}
				call, ok := unparen(expression.X).(*ast.CallExpr)
				if !ok || entry.callOperation(call) != "ExtensionReceiver" {
					continue
				}
				indexed, ok := unparen(call.Fun).(*ast.IndexExpr)
				if !ok || len(call.Args) != 1 || parameter == nil || !entry.isParameter(call.Args[0], parameter) {
					entry.errorAt("P5_EXTENSION_RECEIVER", "ExtensionReceiver requires one concrete pointer receiver type and the schema destination", call)
					continue
				}
				pointer, _ := types.Unalias(pkg.TypesInfo.TypeOf(indexed.Index)).(*types.Pointer)
				var named *types.Named
				if pointer != nil {
					named, _ = types.Unalias(pointer.Elem()).(*types.Named)
				}
				if named == nil || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != pkg.PkgPath || named.TypeParams().Len() != 0 {
					entry.errorAt("P5_EXTENSION_RECEIVER", "ExtensionReceiver must name a non-generic pointer to a schema-package struct", indexed.Index)
					continue
				}
				if _, ok := named.Underlying().(*types.Struct); !ok {
					entry.errorAt("P5_EXTENSION_RECEIVER", "ExtensionReceiver must name a pointer to a struct", indexed.Index)
					continue
				}
				receiver := goNamedType(named)
				if receivers[receiver] {
					entry.errorAt("P5_EXTENSION_RECEIVER_DUPLICATE", "extension receiver is registered more than once", call)
					continue
				}
				receivers[receiver] = true
			}
		}
	}
	return receivers, entry.diagnostics
}
