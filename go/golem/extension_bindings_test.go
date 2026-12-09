package golem

import "testing"

type extensionReceiver struct{ prefix string }

func (receiver *extensionReceiver) Greeting(value string) string { return receiver.prefix + value }

func (receiver extensionReceiver) ValueGreeting(value string) string { return receiver.prefix + value }

func TestExtensionBindingsValidateCanonicalReceiverInventory(t *testing.T) {
	for _, declaration := range []struct {
		name     string
		resolver func(string) string
		invoke   func(string) string
	}{
		{name: "Greeting", resolver: (*extensionReceiver)(nil).Greeting, invoke: (&extensionReceiver{prefix: "bound:"}).Greeting},
		{name: "ValueGreeting", resolver: new(extensionReceiver).ValueGreeting, invoke: extensionReceiver{prefix: "bound:"}.ValueGreeting},
	} {
		binding, err := RuntimeBindExtension(declaration.resolver, declaration.invoke)
		if err != nil {
			t.Fatal(err)
		}
		bindings, err := RuntimeExtensionBindingsOf([]any{declaration.resolver}, binding)
		if err != nil {
			t.Fatal(err)
		}
		required := []RuntimeExtensionDeclaration{{PackagePath: "github.com/eleven-am/golem/go/golem", Receiver: "extensionReceiver", Method: declaration.name}}
		if err := RuntimeValidateExtensionBindings(bindings, required); err != nil {
			t.Fatal(err)
		}
		if err := RuntimeValidateExtensionBindings(RuntimeExtensionBindings{}, required); err == nil {
			t.Fatal("missing required application invocation accepted")
		}
		required[0].Method = "Undeclared"
		if err := RuntimeValidateExtensionBindings(bindings, required); err == nil {
			t.Fatal("different canonical receiver method accepted")
		}
	}
}

func TestExtensionBindingsRejectMethodExpressionsAsCanonicalDeclarations(t *testing.T) {
	for _, test := range []struct {
		name       string
		expression any
	}{
		{name: "Greeting", expression: (*extensionReceiver).Greeting},
		{name: "ValueGreeting", expression: extensionReceiver.ValueGreeting},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding, err := RuntimeBindExtension(test.expression, test.expression)
			if err != nil {
				t.Fatal(err)
			}
			bindings, err := RuntimeExtensionBindingsOf([]any{test.expression}, binding)
			if err != nil {
				t.Fatal(err)
			}
			required := []RuntimeExtensionDeclaration{{PackagePath: "github.com/eleven-am/golem/go/golem", Receiver: "extensionReceiver", Method: test.name}}
			if err := RuntimeValidateExtensionBindings(bindings, required); err == nil {
				t.Fatal("method-expression catalog was accepted although generated method-value dispatch cannot resolve its function identity")
			}
		})
	}
}

func extensionGreeting(value string) string { return value }

func anotherExtensionGreeting(value string) string { return value }

func TestExtensionBindingsKeepEachApplicationInvocationSeparate(t *testing.T) {
	makeBindings := func(prefix string) RuntimeExtensionBindings {
		binding, err := RuntimeBindExtension(extensionGreeting, func(value string) string { return prefix + value })
		if err != nil {
			t.Fatal(err)
		}
		bindings, err := RuntimeExtensionBindingsOf([]any{extensionGreeting}, binding)
		if err != nil {
			t.Fatal(err)
		}
		return bindings
	}
	first := makeBindings("first:")
	second := makeBindings("second:")
	for _, test := range []struct {
		bindings RuntimeExtensionBindings
		want     string
	}{{first, "first:value"}, {second, "second:value"}, {first, "first:value"}} {
		invoke, err := RuntimeResolveExtension(test.bindings, extensionGreeting)
		if err != nil {
			t.Fatal(err)
		}
		if got := invoke("value"); got != test.want {
			t.Fatalf("greeting = %q, want %q", got, test.want)
		}
	}
}

func TestExtensionBindingsRejectMissingDuplicateAndUndeclaredBindings(t *testing.T) {
	bound, err := RuntimeBindExtension(extensionGreeting, func(value string) string { return "bound:" + value })
	if err != nil {
		t.Fatal(err)
	}
	other, err := RuntimeBindExtension(anotherExtensionGreeting, anotherExtensionGreeting)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		expected []any
		bindings []RuntimeExtensionBinding
	}{
		{name: "missing", expected: []any{extensionGreeting}},
		{name: "duplicate", expected: []any{extensionGreeting}, bindings: []RuntimeExtensionBinding{bound, bound}},
		{name: "undeclared", expected: []any{extensionGreeting}, bindings: []RuntimeExtensionBinding{bound, other}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := RuntimeExtensionBindingsOf(test.expected, test.bindings...); err == nil {
				t.Fatal("invalid extension bindings accepted")
			}
		})
	}
}

func TestExtensionBindingsPreserveAnUnboundLegacyFunction(t *testing.T) {
	invoke, err := RuntimeResolveExtension(RuntimeExtensionBindings{}, extensionGreeting)
	if err != nil {
		t.Fatal(err)
	}
	if got := invoke("legacy"); got != "legacy" {
		t.Fatalf("greeting = %q, want legacy", got)
	}
}

func TestExtensionBindingsRejectNilCallables(t *testing.T) {
	var missing func(string) string
	if _, err := RuntimeBindExtension(extensionGreeting, missing); err == nil {
		t.Fatal("nil invocation accepted")
	}
	if _, err := RuntimeBindExtension(missing, extensionGreeting); err == nil {
		t.Fatal("nil declaration accepted")
	}
	if _, err := RuntimeBindExtension[any](extensionGreeting, func(value int) int { return value }); err == nil {
		t.Fatal("type-erased invocation with a different signature accepted")
	}
}
