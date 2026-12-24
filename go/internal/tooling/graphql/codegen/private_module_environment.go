package codegen

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

// privateModuleEnvironment returns the go command environment overrides under
// which the private module loads: the request's overrides, then no workspace,
// then the GOFLAGS the request's go commands use with their module flags
// replaced by -mod=mod, because the private module owns its module file and
// completes it.
func privateModuleEnvironment(requestEnvironment []string) []string {
	flags := []string{}
	for _, flag := range strings.Fields(effectiveValue("GOFLAGS", requestEnvironment)) {
		name, _, _ := strings.Cut(strings.TrimLeft(flag, "-"), "=")
		if name != "mod" && name != "modfile" {
			flags = append(flags, flag)
		}
	}
	flags = append(flags, "-mod=mod")
	return append(slices.Clone(requestEnvironment), "GOWORK=off", "GOFLAGS="+strings.Join(flags, " "))
}

// effectiveValue returns the value a go command started with the process
// environment and overrides sees for name: the last entry that sets it.
func effectiveValue(name string, overrides []string) string {
	value := os.Getenv(name)
	for _, entry := range overrides {
		if entryName, entryValue, ok := strings.Cut(entry, "="); ok && entryName == name {
			value = entryValue
		}
	}
	return value
}

// verifyPrivateModuleLoads loads packages and everything they import in the
// private module in directory, under the environment overrides gqlgen runs
// with. gqlgen reports a package it cannot load only as a type it cannot find;
// this returns the go command's own explanation instead.
func verifyPrivateModuleLoads(directory string, environment []string, packages []string) error {
	command, err := gotoolchain.Command(context.Background(), environment, append([]string{"list", "-deps"}, packages...)...)
	if err != nil {
		return err
	}
	command.Dir = directory
	if _, err := command.Output(); err != nil {
		return fmt.Errorf("load the private gqlgen module: %w", goCommandFailure(err))
	}
	return nil
}
