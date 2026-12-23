package golem

import (
	"fmt"
	"reflect"
	"strings"
)

// RuntimeExtensionBinding pairs one extension method declaration with the
// application's bound invocation of it. It is used by the golem runtime;
// applications do not use it directly.
type RuntimeExtensionBinding struct {
	declaration operationReference
	invoke      any
}

// RuntimeExtensionBindings is an application's validated set of extension
// bindings, keyed by declaration. It is used by the golem runtime; applications
// do not use it directly.
type RuntimeExtensionBindings struct {
	byDeclaration map[uintptr]RuntimeExtensionBinding
}

// RuntimeExtensionDeclaration names one extension method the schema contract
// requires an application receiver for, by package path, receiver type, and
// method. It is used by the golem runtime; applications do not use it directly.
type RuntimeExtensionDeclaration struct {
	PackagePath string
	Receiver    string
	Method      string
}

// RuntimeValidateExtensionBindings checks that bindings cover exactly the
// required declarations, failing on an incomplete declaration, a binding the
// contract does not declare or binds twice, or a missing binding.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeValidateExtensionBindings(bindings RuntimeExtensionBindings, required []RuntimeExtensionDeclaration) error {
	wanted := make(map[RuntimeExtensionDeclaration]bool, len(required))
	identities := make(map[string]RuntimeExtensionDeclaration, len(required)*2)
	for _, declaration := range required {
		if declaration.PackagePath == "" || declaration.Receiver == "" || declaration.Method == "" {
			return fmt.Errorf("extension declaration is incomplete")
		}
		wanted[declaration] = false
		identities[declaration.PackagePath+"."+declaration.Receiver+"."+declaration.Method] = declaration
		identities[declaration.PackagePath+".(*"+declaration.Receiver+")."+declaration.Method] = declaration
	}
	for _, binding := range bindings.byDeclaration {
		name, boundMethod := strings.CutSuffix(binding.declaration.name, "-fm")
		if !boundMethod {
			return fmt.Errorf("extension %s requires a canonical bound method declaration", binding.declaration.name)
		}
		declaration, found := identities[name]
		if !found {
			return fmt.Errorf("extension %s is absent from the schema contract", binding.declaration.name)
		}
		if wanted[declaration] {
			return fmt.Errorf("extension %s is bound more than once", binding.declaration.name)
		}
		wanted[declaration] = true
	}
	for _, declaration := range required {
		if !wanted[declaration] {
			return fmt.Errorf("extension %s.%s requires an application receiver", declaration.Receiver, declaration.Method)
		}
	}
	return nil
}

// RuntimeBindExtension binds invoke as the implementation of declaration,
// failing when either is missing or their types differ. It is called by
// generated code; applications do not call it directly.
func RuntimeBindExtension[F any](declaration, invoke F) (RuntimeExtensionBinding, error) {
	reference := operationReferenceOf(declaration)
	value := reflect.ValueOf(invoke)
	if reference.entry == 0 || !value.IsValid() || value.Kind() != reflect.Func || value.IsNil() {
		return RuntimeExtensionBinding{}, fmt.Errorf("extension binding requires a declaration and invocation")
	}
	if reflect.TypeOf(declaration) != value.Type() {
		return RuntimeExtensionBinding{}, fmt.Errorf("extension invocation does not match its declaration type")
	}
	return RuntimeExtensionBinding{declaration: reference, invoke: invoke}, nil
}

// RuntimeExtensionBindingsOf collects supplied into a binding set, failing
// when a binding is undeclared or repeated or an expected declaration is
// unbound. It is called by generated code; applications do not call it directly.
func RuntimeExtensionBindingsOf(expected []any, supplied ...RuntimeExtensionBinding) (RuntimeExtensionBindings, error) {
	wanted := make(map[uintptr]operationReference, len(expected))
	for _, declaration := range expected {
		reference := operationReferenceOf(declaration)
		if reference.entry == 0 {
			return RuntimeExtensionBindings{}, fmt.Errorf("extension declaration is unavailable")
		}
		wanted[reference.entry] = reference
	}
	bound := make(map[uintptr]RuntimeExtensionBinding, len(supplied))
	for _, binding := range supplied {
		reference := binding.declaration
		if _, present := wanted[reference.entry]; !present || binding.invoke == nil {
			return RuntimeExtensionBindings{}, fmt.Errorf("extension %s was not declared", reference.name)
		}
		if _, duplicate := bound[reference.entry]; duplicate {
			return RuntimeExtensionBindings{}, fmt.Errorf("extension %s is bound more than once", reference.name)
		}
		bound[reference.entry] = binding
	}
	for _, declaration := range expected {
		reference := operationReferenceOf(declaration)
		if _, present := bound[reference.entry]; !present {
			return RuntimeExtensionBindings{}, fmt.Errorf("extension %s requires an application receiver", reference.name)
		}
	}
	return RuntimeExtensionBindings{byDeclaration: bound}, nil
}

// RuntimeResolveExtension returns the invocation bound to declaration, or
// declaration itself when it has no binding, failing when declaration is
// unavailable or its binding has another type. It is called by the golem
// runtime; applications do not call it directly.
func RuntimeResolveExtension[F any](bindings RuntimeExtensionBindings, declaration F) (F, error) {
	reference := operationReferenceOf(declaration)
	if reference.entry == 0 {
		var zero F
		return zero, fmt.Errorf("extension declaration is unavailable")
	}
	binding, present := bindings.byDeclaration[reference.entry]
	if !present {
		return declaration, nil
	}
	invoke, valid := binding.invoke.(F)
	if !valid {
		var zero F
		return zero, fmt.Errorf("extension %s invocation does not match its declaration", reference.name)
	}
	return invoke, nil
}
