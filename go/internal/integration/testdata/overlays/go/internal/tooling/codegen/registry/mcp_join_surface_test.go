package registry

import (
	"slices"
	"testing"
)

func TestMCPJoinShellMatchesFinalCallerABI(t *testing.T) {
	request := optimisticConcurrencyRegistryRequest(t, false)
	request.MCP = true
	final, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	shell, err := EmitShell(ShellRequest{
		AppPackage: request.AppPackage, Actor: request.Actor, Model: request.Schema.Model,
		Contract: request.Schema.Contract, GolemImportPath: request.GolemImportPath, MCP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	surface, err := EmitSurface(SurfaceRequest{
		AppPackage: request.AppPackage, Actor: request.Actor, Model: request.Schema.Model,
		ModelPackages: request.ModelPackages, Contract: request.Schema.Contract,
		GolemImportPath: request.GolemImportPath, MCP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, want := callerABI(t, shell.Source), callerABI(t, final.Source)
	if !slices.Equal(got, want) {
		t.Fatalf("MCP shell caller ABI differs from final registry\nshell: %v\nfinal: %v", got, want)
	}
	if got := callerABI(t, surface.Source); !slices.Equal(got, want) {
		t.Fatalf("MCP surface caller ABI differs from final registry\nsurface: %v\nfinal: %v", got, want)
	}
	if !slices.Contains(want, "method *Caller[P].JoinMCPTransaction(context.Context,func(context.Context, *CallerTx[P]) error) (bool,error)") {
		t.Fatalf("final registry is missing the typed MCP join: %v", want)
	}
}
