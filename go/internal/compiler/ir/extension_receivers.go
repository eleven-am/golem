package ir

import (
	"fmt"
	"go/token"
	"sort"
)

type ExtensionMethodIdentity struct {
	PackagePath string
	Receiver    GoNamedTypeIR
	Name        string
}

func InstanceExtensionMethods(contract ContractIR) ([]ExtensionMethodIdentity, error) {
	for _, method := range contract.Methods {
		if (method.Kind == "hook" || method.Kind == "policy") && (method.Instance || method.ReadScope) {
			return nil, fmt.Errorf("%s method %s cannot use extension-only capabilities", method.Kind, method.Name)
		}
	}
	receivers := make(map[GoNamedTypeIR]bool, len(contract.ExtensionReceivers))
	packagePath := ""
	for _, receiver := range contract.ExtensionReceivers {
		if receiver.PackagePath == "" || receiver.Name == "_" || !token.IsIdentifier(receiver.Name) {
			return nil, fmt.Errorf("extension receiver declaration is incomplete")
		}
		if packagePath != "" && receiver.PackagePath != packagePath {
			return nil, fmt.Errorf("extension receivers must belong to one schema package")
		}
		packagePath = receiver.PackagePath
		if receivers[receiver] {
			return nil, fmt.Errorf("extension receiver %s is declared more than once", receiver.Name)
		}
		receivers[receiver] = true
	}
	var attached []AttachedMethodIR
	for _, operation := range contract.CustomOperations {
		if operation.Resolver.ReadScope {
			return nil, fmt.Errorf("custom operation %s cannot use a computed read scope", operation.Name)
		}
		attached = append(attached, operation.Resolver)
	}
	for _, operation := range contract.TxOperations {
		if operation.Operation.ReadScope {
			return nil, fmt.Errorf("transaction operation %s cannot use a computed read scope", operation.Name)
		}
		attached = append(attached, operation.Operation)
	}
	for _, model := range contract.Models {
		for _, field := range model.Computed {
			attached = append(attached, field.Resolver)
			if field.Batch == nil {
				continue
			}
			if field.Resolver.Instance != field.Batch.Loader.Instance || field.Resolver.ReadScope != field.Batch.Loader.ReadScope || field.Resolver.PackagePath != field.Batch.Loader.PackagePath || field.Resolver.Receiver != field.Batch.Loader.Receiver || field.Resolver.Name != field.Batch.Loader.Name {
				return nil, fmt.Errorf("computed batch %s has inconsistent extension capabilities", field.Name)
			}
			attached = append(attached, field.Batch.Loader)
			if field.Batch.CacheKey != nil {
				if field.Batch.CacheKey.ReadScope {
					return nil, fmt.Errorf("computed cache-key codec cannot use a read scope")
				}
				attached = append(attached, *field.Batch.CacheKey)
			}
		}
	}
	seen := make(map[ExtensionMethodIdentity]bool)
	var result []ExtensionMethodIdentity
	for _, method := range attached {
		if !method.Instance {
			continue
		}
		if method.PackagePath == "" || method.PackagePath != method.Receiver.PackagePath || method.Name == "_" || !token.IsIdentifier(method.Name) || !receivers[method.Receiver] {
			return nil, fmt.Errorf("instance extension %s requires its declared receiver", method.Name)
		}
		identity := ExtensionMethodIdentity{PackagePath: method.PackagePath, Receiver: method.Receiver, Name: method.Name}
		if seen[identity] {
			continue
		}
		seen[identity] = true
		result = append(result, identity)
	}
	sort.Slice(result, func(i, j int) bool {
		left, right := result[i], result[j]
		if left.PackagePath != right.PackagePath {
			return left.PackagePath < right.PackagePath
		}
		if left.Receiver.Name != right.Receiver.Name {
			return left.Receiver.Name < right.Receiver.Name
		}
		return left.Name < right.Name
	})
	return result, nil
}
