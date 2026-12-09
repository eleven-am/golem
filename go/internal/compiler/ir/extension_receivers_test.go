package ir

import (
	"bytes"
	"reflect"
	"testing"
)

func TestInstanceExtensionMethodsUseDeclaredReceiversAndCanonicalIdentity(t *testing.T) {
	receiver := GoNamedTypeIR{PackagePath: "example.test/app", Name: "Handlers"}
	method := AttachedMethodIR{Instance: true, PackagePath: receiver.PackagePath, Receiver: receiver, Name: "Greeting"}
	contract := ContractIR{ExtensionReceivers: []GoNamedTypeIR{receiver}, CustomOperations: []CustomOperationContractIR{{Resolver: method}, {Resolver: method}}}
	methods, err := InstanceExtensionMethods(contract)
	if err != nil {
		t.Fatal(err)
	}
	want := []ExtensionMethodIdentity{{PackagePath: receiver.PackagePath, Receiver: receiver, Name: "Greeting"}}
	if !reflect.DeepEqual(methods, want) {
		t.Fatalf("instance identities = %#v, want %#v", methods, want)
	}
	methods[0].Name = "changed"
	if contract.CustomOperations[0].Resolver.Name != "Greeting" {
		t.Fatal("returned identities changed the contract")
	}
	contract.ExtensionReceivers = nil
	if _, err := InstanceExtensionMethods(contract); err == nil {
		t.Fatal("instance method without a declaration was accepted")
	}
}

func TestCanonicalContractSortsExtensionDeclarationsWithoutChangingItsInput(t *testing.T) {
	first := GoNamedTypeIR{PackagePath: "example.test/app", Name: "First"}
	second := GoNamedTypeIR{PackagePath: "example.test/app", Name: "Second"}
	contract := ContractIR{FormatVersion: ContractFormatVersion, ExtensionReceivers: []GoNamedTypeIR{second, first}}
	encoded, err := CanonicalContract(contract)
	if err != nil {
		t.Fatal(err)
	}
	if contract.ExtensionReceivers[0] != second {
		t.Fatal("canonicalization changed the caller's declaration order")
	}
	firstAt, secondAt := bytes.Index(encoded, []byte(`"name":"First"`)), bytes.Index(encoded, []byte(`"name":"Second"`))
	if firstAt < 0 || secondAt < 0 || firstAt > secondAt {
		t.Fatalf("receiver declarations were not sorted: %s", encoded)
	}
	contract.ExtensionReceivers = []GoNamedTypeIR{first, first}
	if _, err := CanonicalContract(contract); err == nil {
		t.Fatal("duplicate receiver declarations were accepted")
	}
}

func TestInstanceExtensionMethodsRejectComputedReadScopeOutsideComputedHandlers(t *testing.T) {
	method := AttachedMethodIR{PackagePath: "example.test/app", Name: "Handler", ReadScope: true}
	for _, contract := range []ContractIR{
		{CustomOperations: []CustomOperationContractIR{{Resolver: method}}},
		{TxOperations: []TxOperationContractIR{{Operation: method}}},
		{Models: []ModelContractIR{{Computed: []ComputedFieldContractIR{{Batch: &ComputedBatchContractIR{CacheKey: &method}}}}}},
	} {
		if _, err := InstanceExtensionMethods(contract); err == nil {
			t.Fatal("computed read scope was accepted outside a computed handler")
		}
	}
}

func TestModelBindingMethodsRejectExtensionOnlyCapabilities(t *testing.T) {
	model := ModelID("model")
	receiver := GoNamedTypeIR{PackagePath: "example.test/app", Name: "User"}
	actor := GoNamedTypeIR{PackagePath: "example.test/app", Name: "Actor"}
	for _, method := range []AttachedMethodIR{
		{ModelID: &model, Receiver: receiver, Name: "BeforeCreate", Kind: "hook"},
		{ModelID: &model, Receiver: receiver, Name: "DefinePolicy", Kind: "policy", Actor: &actor},
	} {
		t.Run(method.Kind, func(t *testing.T) {
			control := ContractIR{FormatVersion: ContractFormatVersion, Methods: []AttachedMethodIR{method}}
			if _, err := CanonicalContract(control); err != nil {
				t.Fatalf("ordinary model binding was rejected: %v", err)
			}
			for _, capability := range []struct {
				name                string
				instance, readScope bool
			}{{"instance", true, false}, {"computed read scope", false, true}} {
				t.Run(capability.name, func(t *testing.T) {
					contract := ContractIR{FormatVersion: ContractFormatVersion, Methods: []AttachedMethodIR{method}}
					contract.Methods[0].Instance = capability.instance
					contract.Methods[0].ReadScope = capability.readScope
					if _, err := CanonicalContract(contract); err == nil {
						t.Fatal("ordinary model binding admitted extension-only capabilities")
					}
				})
			}
		})
	}
}
