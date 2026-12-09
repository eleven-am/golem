package registry

import (
	"bytes"
	"fmt"
	"sort"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

type extensionReceiver struct {
	name     string
	typeName string
}

type extensionInvocation struct {
	declaration string
	receiver    string
	method      string
}

type extensionReceivers struct {
	receivers []extensionReceiver
	methods   []extensionInvocation
}

func renderRegistryCallable(method ir.AttachedMethodIR, qualify func(string, string) string) string {
	prefix := qualify(method.PackagePath, "resolvers")
	if prefix != "" {
		prefix += "."
	}
	if method.Receiver.Name != "" {
		receiver := qualify(method.Receiver.PackagePath, "resolvers")
		if receiver != "" {
			receiver += "."
		}
		return "new(" + receiver + method.Receiver.Name + ")." + method.Name
	}
	return prefix + method.Name
}

func collectExtensionInvocations(contract ir.ContractIR, qualify func(string, string) string) (extensionReceivers, error) {
	methods, err := ir.InstanceExtensionMethods(contract)
	if err != nil {
		return extensionReceivers{}, err
	}
	receivers := append([]ir.GoNamedTypeIR(nil), contract.ExtensionReceivers...)
	sort.Slice(receivers, func(i, j int) bool {
		if receivers[i].PackagePath != receivers[j].PackagePath {
			return receivers[i].PackagePath < receivers[j].PackagePath
		}
		return receivers[i].Name < receivers[j].Name
	})
	result := extensionReceivers{}
	for _, receiver := range receivers {
		typeName := qualify(receiver.PackagePath, "resolvers")
		if typeName != "" {
			typeName += "."
		}
		result.receivers = append(result.receivers, extensionReceiver{name: receiver.Name, typeName: "*" + typeName + receiver.Name})
	}
	for _, method := range methods {
		declaration := renderRegistryCallable(ir.AttachedMethodIR{PackagePath: method.PackagePath, Receiver: method.Receiver, Name: method.Name}, qualify)
		result.methods = append(result.methods, extensionInvocation{declaration: declaration, receiver: method.Receiver.Name, method: method.Name})
	}
	return result, nil
}

func (extensions extensionReceivers) emitType(source *bytes.Buffer) {
	if len(extensions.receivers) == 0 {
		return
	}
	source.WriteString("\ntype ExtensionReceivers struct {\n")
	for _, receiver := range extensions.receivers {
		fmt.Fprintf(source, "\t%s %s\n", receiver.name, receiver.typeName)
	}
	source.WriteString("}\n")
}

func (extensions extensionReceivers) emitBindings(source *bytes.Buffer, golemAlias, fmtAlias string) {
	if len(extensions.methods) == 0 {
		return
	}
	required := make(map[string]bool)
	for _, method := range extensions.methods {
		required[method.receiver] = true
	}
	for _, receiver := range extensions.receivers {
		if !required[receiver.name] {
			continue
		}
		fmt.Fprintf(source, "\tif config.Extensions.%s == nil { return nil, %s.Errorf(%q) }\n", receiver.name, fmtAlias, "extension receiver "+receiver.name+" is required")
	}
	for index, method := range extensions.methods {
		fmt.Fprintf(source, "\textension%d, err := %s.RuntimeBindExtension(%s, config.Extensions.%s.%s)\n\tif err != nil { return nil, err }\n", index, golemAlias, method.declaration, method.receiver, method.method)
	}
	fmt.Fprintf(source, "\textensionBindings, err := %s.RuntimeExtensionBindingsOf([]any{", golemAlias)
	for _, method := range extensions.methods {
		fmt.Fprintf(source, "%s,", method.declaration)
	}
	source.WriteString("}")
	for index := range extensions.methods {
		fmt.Fprintf(source, ", extension%d", index)
	}
	source.WriteString(")\n\tif err != nil { return nil, err }\n\tengineConfig.ExtensionBindings = extensionBindings\n")
}
