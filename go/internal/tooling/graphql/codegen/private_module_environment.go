package codegen

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

// privateModuleEnvironment returns the go command environment overrides under
// which the private module loads: the request's overrides, then no workspace,
// then the GOFLAGS the request's go commands use, from the environment or the
// go environment file, with their module flags replaced by -mod=mod, because
// the private module owns its module file and completes it. It fails when the
// go command cannot report its GOFLAGS.
func privateModuleEnvironment(requestEnvironment []string) ([]string, error) {
	command, err := gotoolchain.Command(context.Background(), requestEnvironment, "env", "GOFLAGS")
	if err != nil {
		return nil, err
	}
	output, err := gotoolchain.Output(command)
	if err != nil {
		return nil, fmt.Errorf("read the go flags for the private gqlgen module: %w", err)
	}
	flags := []string{}
	for _, flag := range strings.Fields(string(output)) {
		name, _, _ := strings.Cut(strings.TrimLeft(flag, "-"), "=")
		if name != "mod" && name != "modfile" {
			flags = append(flags, flag)
		}
	}
	flags = append(flags, "-mod=mod")
	return append(slices.Clone(requestEnvironment), "GOWORK=off", "GOFLAGS="+strings.Join(flags, " ")), nil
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
	if _, err := gotoolchain.Output(command); err != nil {
		return fmt.Errorf("load the private gqlgen module: %w", err)
	}
	return nil
}
