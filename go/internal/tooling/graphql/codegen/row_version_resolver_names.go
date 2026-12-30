package codegen

import (
	"strconv"

	gqlcodegen "github.com/99designs/gqlgen/codegen"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

type rowVersionResolverNames struct{}

func (rowVersionResolverNames) Name() string { return "golem-row-version-resolver-names" }

// GenerateCode runs before gqlgen's resolver and executor generation. Only the
// conflicting Go identifier changes. The executor continues to dispatch by the
// original GraphQL field name.
func (rowVersionResolverNames) GenerateCode(data *gqlcodegen.Data) error {
	for _, object := range data.Objects {
		var version *gqlcodegen.Field
		for _, field := range object.Fields {
			if field.Name == ir.RowVersionGraphQLName && field.IsResolver {
				version = field
				break
			}
		}
		if version == nil {
			continue
		}
		used := make(map[string]bool, len(object.Fields))
		for _, field := range object.Fields {
			if field != version {
				used[field.GoFieldName] = true
			}
		}
		if !used[version.GoFieldName] {
			continue
		}

		const base = "GolemRowVersionField"
		name := base
		for suffix := 2; used[name]; suffix++ {
			name = base + strconv.Itoa(suffix)
		}
		version.GoFieldName = name
	}
	return nil
}
