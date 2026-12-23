package codegen

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	gqlast "github.com/vektah/gqlparser/v2/ast"
)

const (
	executableFileTemplate = "zz_golem_graphql_exec_{name}.gen.go"
	gqlgenRootFilename     = "root_.generated.go"
	builtinOwnerStem       = "builtin"
	sharedOwnerStem        = "shared"
)

// typeOwnerPlugin is a gqlgen schema mutator that files each type's
// executable code under its owner. gqlgen's follow-schema layout writes one
// file per schema source, so every definition is given the synthetic source
// of its owner; the schema text gqlgen embeds is unchanged.
type typeOwnerPlugin struct {
	owners  map[string]string
	sources map[string]*gqlast.Source
}

func newTypeOwnerPlugin(owners map[string]string) *typeOwnerPlugin {
	return &typeOwnerPlugin{owners: owners, sources: map[string]*gqlast.Source{}}
}

func (*typeOwnerPlugin) Name() string { return "golem-type-owners" }

// MutateSchema moves every type to its owner's source: gqlgen's built-ins to
// builtin, declared types to the owner Request.TypeOwners names, and anything
// else to shared. Directives keep their positions, because gqlgen selects the
// root file's runtime directives by their original source.
func (plugin *typeOwnerPlugin) MutateSchema(schema *gqlast.Schema) error {
	for name, definition := range schema.Types {
		stem := sharedOwnerStem
		if definition.BuiltIn {
			stem = builtinOwnerStem
		} else if owner, ok := plugin.owners[name]; ok {
			stem = ownerFileStem(owner)
		}
		definition.Position = plugin.positionIn(definition.Position, stem)
	}
	return nil
}

func (plugin *typeOwnerPlugin) positionIn(original *gqlast.Position, stem string) *gqlast.Position {
	source, ok := plugin.sources[stem]
	if !ok {
		source = &gqlast.Source{Name: stem + ".graphqls"}
		plugin.sources[stem] = source
	}
	position := gqlast.Position{}
	if original != nil {
		position = *original
	}
	position.Src = source
	return &position
}

// ownerFileStem turns a type owner into the lower snake-case part of its
// file name, such as post_tag for PostTag. Owners whose stems coincide share
// one file.
func ownerFileStem(owner string) string {
	runes := []rune(owner)
	var stem strings.Builder
	for index, current := range runes {
		if index > 0 && unicode.IsUpper(current) {
			previous := runes[index-1]
			nextIsLower := index+1 < len(runes) && unicode.IsLower(runes[index+1])
			if unicode.IsLower(previous) || unicode.IsDigit(previous) || (unicode.IsUpper(previous) && nextIsLower) {
				stem.WriteByte('_')
			}
		}
		stem.WriteRune(unicode.ToLower(current))
	}
	return stem.String()
}

// publishRootExecutable renames the root file gqlgen wrote to directory to
// ExecutableFilename, the name golem publishes it under.
func publishRootExecutable(directory string) error {
	if err := os.Rename(filepath.Join(directory, gqlgenRootFilename), filepath.Join(directory, ExecutableFilename)); err != nil {
		return fmt.Errorf("rename generated gqlgen root executable: %w", err)
	}
	return nil
}

// executableFiles lists the executable files in directory, sorted by name:
// ExecutableFilename followed by one file per owner.
func executableFiles(directory string) ([]GeneratedFile, error) {
	owned, err := filepath.Glob(filepath.Join(directory, strings.ReplaceAll(executableFileTemplate, "{name}", "*")))
	if err != nil {
		return nil, fmt.Errorf("list generated gqlgen executables: %w", err)
	}
	files := []GeneratedFile{{Filename: ExecutableFilename}}
	for _, path := range owned {
		files = append(files, GeneratedFile{Filename: filepath.Base(path)})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Filename < files[j].Filename })
	return files, nil
}
