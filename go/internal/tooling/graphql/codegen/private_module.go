package codegen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/tooling/gomodfile"
	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
	"golang.org/x/mod/modfile"
)

const gqlgenGraphQLPackage = "github.com/99designs/gqlgen/graphql"

// privateModule is the throwaway Go module in which gqlgen type-checks the
// packages the generated executable binds to. It requires exactly the module
// versions and replacements the consumer selects for those packages and
// carries the checksums the consumer already trusts, so it loads wherever the
// consumer's own build does. directories are the selected modules that are
// local source trees rather than immutable versions.
type privateModule struct {
	source      []byte
	sums        []byte
	directories []string
}

// selectedModule is a module the consumer's build selects, as go list reports
// it. A module without a version is a main module of the consumer's build.
type selectedModule struct {
	Path    string
	Version string
	Dir     string
	Replace *selectedModule
}

// localDirectory returns the source tree the module is built from when that
// is a directory instead of an immutable version, or the empty string.
func (module selectedModule) localDirectory() string {
	if module.Replace != nil {
		if module.Replace.Version == "" {
			return module.Replace.Dir
		}
		return ""
	}
	if module.Version == "" {
		return module.Dir
	}
	return ""
}

func bindPackages(request Request) []string {
	return []string{gqlgenGraphQLPackage, request.GraphQLImportPath}
}

// resolvePrivateGQLGenModule builds the private module for the consumer
// module in consumerModuleDir, without changing the consumer's module files.
func resolvePrivateGQLGenModule(request Request, consumerModuleDir string) (privateModule, error) {
	selected, err := resolveConsumerModules(consumerModuleDir, request.Env, bindPackages(request))
	if err != nil {
		return privateModule{}, err
	}
	source, err := privateGQLGenModuleSource(selected)
	if err != nil {
		return privateModule{}, err
	}
	sums, err := gomodfile.Sums(context.Background(), consumerModuleDir, request.Env)
	if err != nil {
		return privateModule{}, fmt.Errorf("read consumer module sums for private gqlgen generation: %w", err)
	}
	module := privateModule{source: source, sums: sums}
	for _, selection := range selected {
		if directory := selection.localDirectory(); directory != "" {
			module.directories = append(module.directories, directory)
		}
	}
	return module, nil
}

// resolveConsumerModules returns, ordered by path, the modules the consumer
// module in directory selects for packages and everything they import, with
// the consumer's replacements. The consumer is loaded the way its prospective
// generated source is type-checked, so its go.mod and go.sum are not
// rewritten; a failure carries the go command's own explanation.
func resolveConsumerModules(directory string, requestedEnvironment []string, packages []string) ([]selectedModule, error) {
	ctx := context.Background()
	buildFlags, cleanup, err := gomodfile.IsolatedBuildFlags(ctx, directory, requestedEnvironment)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	arguments := append([]string{"list", "-deps", "-json=Module"}, buildFlags...)
	command, err := gotoolchain.Command(ctx, requestedEnvironment, append(arguments, packages...)...)
	if err != nil {
		return nil, err
	}
	command.Dir = directory
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("resolve the modules the consumer selects for private gqlgen generation: %w", goCommandFailure(err))
	}
	byPath := map[string]selectedModule{}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var listed struct{ Module *selectedModule }
		if err := decoder.Decode(&listed); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode the modules the consumer selects for private gqlgen generation: %w", err)
		}
		if listed.Module != nil {
			byPath[listed.Module.Path] = *listed.Module
		}
	}
	selected := make([]selectedModule, 0, len(byPath))
	for _, module := range byPath {
		selected = append(selected, module)
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Path < selected[j].Path })
	return selected, nil
}

// privateGQLGenModuleSource renders the private module's go.mod: the language
// version of the linked Go release, one requirement per selected module and
// the replacement the consumer applies to it. A main module of the consumer's
// build is replaced by its directory.
func privateGQLGenModuleSource(selected []selectedModule) ([]byte, error) {
	file := new(modfile.File)
	if err := file.AddModuleStmt("golem.invalid/gqlgentmp"); err != nil {
		return nil, fmt.Errorf("declare private gqlgen module: %w", err)
	}
	if err := file.AddGoStmt(gotoolchain.LanguageVersion()); err != nil {
		return nil, fmt.Errorf("declare private gqlgen module language version: %w", err)
	}
	for _, module := range selected {
		version := module.Version
		if version == "" {
			version = "v0.0.0"
		}
		file.AddNewRequire(module.Path, version, false)
		replacement := module.Replace
		if replacement == nil && module.Version == "" {
			replacement = &selectedModule{Dir: module.Dir}
		}
		if replacement == nil {
			continue
		}
		replacementPath := replacement.Path
		if replacement.Version == "" {
			replacementPath = filepath.ToSlash(replacement.Dir)
		}
		if err := file.AddReplace(module.Path, "", replacementPath, replacement.Version); err != nil {
			return nil, fmt.Errorf("replace %s in private gqlgen module: %w", module.Path, err)
		}
	}
	file.Cleanup()
	source, err := file.Format()
	if err != nil {
		return nil, fmt.Errorf("format private gqlgen module: %w", err)
	}
	return source, nil
}

// write creates the private module's go.mod and go.sum in directory.
func (module privateModule) write(directory string) error {
	if err := os.WriteFile(filepath.Join(directory, "go.mod"), module.source, 0o600); err != nil {
		return fmt.Errorf("write private gqlgen module: %w", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "go.sum"), module.sums, 0o600); err != nil {
		return fmt.Errorf("write private gqlgen module sums: %w", err)
	}
	return nil
}

func goCommandFailure(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return err
}
