package testworkspace

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/mod/modfile"
)

type repositoryModule struct {
	path     string
	identity string
	version  string
}

type repositoryWorkspace struct {
	file    *modfile.WorkFile
	modules []repositoryModule
}

func readRepositoryWorkspace(t testing.TB, coreRoot string) repositoryWorkspace {
	t.Helper()
	root := filepath.Dir(coreRoot)
	source := filepath.Join(root, "go.work")
	encoded, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := modfile.ParseWork(source, encoded, nil)
	if err != nil {
		t.Fatal(err)
	}
	versions := map[string]string{}
	for _, replacement := range workspace.Replace {
		versions[replacement.Old.Path] = replacement.Old.Version
	}
	result := repositoryWorkspace{file: workspace}
	for _, use := range workspace.Use {
		directory := use.Path
		if !filepath.IsAbs(directory) {
			directory = filepath.Join(root, directory)
		}
		encoded, err := os.ReadFile(filepath.Join(directory, "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		identity := modfile.ModulePath(encoded)
		if identity == "" {
			t.Fatalf("workspace member has no module identity: %s", directory)
		}
		result.modules = append(result.modules, repositoryModule{path: directory, identity: identity, version: versions[identity]})
	}
	return result
}

func Create(t testing.TB, coreRoot string, consumers ...string) string {
	t.Helper()
	repository := readRepositoryWorkspace(t, coreRoot)
	workspace := repository.file
	for _, replacement := range append([]*modfile.Replace(nil), workspace.Replace...) {
		for _, member := range repository.modules {
			if replacement.Old.Path == member.identity {
				if err := workspace.AddReplace(member.identity, replacement.Old.Version, filepath.ToSlash(member.path), ""); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, use := range append([]*modfile.Use(nil), workspace.Use...) {
		if err := workspace.DropUse(use.Path); err != nil {
			t.Fatal(err)
		}
	}
	for _, module := range repository.modules {
		if err := workspace.AddUse(filepath.ToSlash(module.path), module.identity); err != nil {
			t.Fatal(err)
		}
	}
	for _, consumer := range consumers {
		directory, err := filepath.Abs(consumer)
		if err != nil {
			t.Fatal(err)
		}
		directory, err = filepath.EvalSymlinks(directory)
		if err != nil {
			t.Fatal(err)
		}
		if err := workspace.AddUse(filepath.ToSlash(directory), ""); err != nil {
			t.Fatal(err)
		}
		consumerModule := readModule(t, directory)
		for _, requirement := range consumerModule.Require {
			for _, member := range repository.modules {
				if requirement.Mod.Path == member.identity {
					if err := workspace.AddReplace(member.identity, requirement.Mod.Version, filepath.ToSlash(member.path), ""); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	workspace.Cleanup()
	path := filepath.Join(t.TempDir(), "go.work")
	if err := os.WriteFile(path, modfile.Format(workspace.Syntax), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func LinkModule(t testing.TB, coreRoot, consumer string) {
	t.Helper()
	path := filepath.Join(consumer, "go.mod")
	module := readModule(t, consumer)
	repository := readRepositoryWorkspace(t, coreRoot)
	for _, member := range repository.modules {
		for _, replacement := range append([]*modfile.Replace(nil), module.Replace...) {
			if replacement.Old.Path == member.identity {
				if err := module.DropReplace(replacement.Old.Path, replacement.Old.Version); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := module.AddReplace(member.identity, "", filepath.ToSlash(member.path), ""); err != nil {
			t.Fatal(err)
		}
		if member.version != "" {
			if err := module.AddRequire(member.identity, member.version); err != nil {
				t.Fatal(err)
			}
		}
	}
	module.Cleanup()
	formatted, err := module.Format()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, formatted, 0600); err != nil {
		t.Fatal(err)
	}
}

func RequireModuleLinks(t testing.TB, coreRoot, consumer string) {
	t.Helper()
	module := readModule(t, consumer)
	repository := readRepositoryWorkspace(t, coreRoot)
	if err := verifyModuleLinks(module, repository.modules, consumer); err != nil {
		t.Fatal(err)
	}
}

func verifyModuleLinks(module *modfile.File, members []repositoryModule, consumer string) error {
	expected := make(map[string]string, len(members))
	for _, member := range members {
		expected[member.identity] = filepath.Clean(member.path)
	}
	for _, replacement := range module.Replace {
		directory, exists := expected[replacement.Old.Path]
		if !exists || replacement.Old.Version != "" || replacement.New.Version != "" {
			return fmt.Errorf("external consumer has unexpected replacement for %s %s", replacement.Old.Path, replacement.Old.Version)
		}
		target := filepath.FromSlash(replacement.New.Path)
		if !filepath.IsAbs(target) {
			target = filepath.Join(consumer, target)
		}
		if filepath.Clean(target) != directory {
			return fmt.Errorf("external consumer replaces %s with %s; want %s", replacement.Old.Path, target, directory)
		}
		delete(expected, replacement.Old.Path)
	}
	if len(expected) != 0 {
		return fmt.Errorf("external consumer is missing %d repository module links", len(expected))
	}
	return nil
}

func readModule(t testing.TB, directory string) *modfile.File {
	t.Helper()
	path := filepath.Join(directory, "go.mod")
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	module, err := modfile.Parse(path, encoded, nil)
	if err != nil {
		t.Fatal(err)
	}
	return module
}

func CoreRoot(t testing.TB) string {
	t.Helper()
	if root := os.Getenv("GOLEM_REPOSITORY_ROOT"); root != "" {
		return filepath.Join(root, "go")
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("integration source identity is unavailable")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(source))))
}
