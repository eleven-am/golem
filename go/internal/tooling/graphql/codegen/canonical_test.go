package codegen

import (
	"bytes"
	"testing"
)

func TestSpellEmptyInterfaceAsAnyRewritesTypesAndLeavesLiteralsAndComments(t *testing.T) {
	source := []byte(`package p

// Echo takes interface{} values.
type Resolver interface {
	Echo(values []interface{}, one interface {
	}, named map[string][]interface{}) ([]interface{}, error)
}

type Named interface {
	Method()
}

var sources = "input Filter { any: interface{} }"

func echo(value interface{}) any { return value.(interface{}) }
`)
	want := []byte(`package p

// Echo takes interface{} values.
type Resolver interface {
	Echo(values []any, one any, named map[string][]any) ([]any, error)
}

type Named interface {
	Method()
}

var sources = "input Filter { any: interface{} }"

func echo(value any) any { return value.(any) }
`)
	got, err := spellEmptyInterfaceAsAny("resolver.go", source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("respelled source:\n%s\nwant:\n%s", got, want)
	}
}

func TestSpellEmptyInterfaceAsAnyFormatsSourceWithoutEmptyInterfaces(t *testing.T) {
	source := []byte("package p\n\nvar   unformatted = \"interface{}\"\n\ntype Value any\n")
	want := []byte("package p\n\nvar unformatted = \"interface{}\"\n\ntype Value any\n")
	got, err := spellEmptyInterfaceAsAny("value.go", source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("source without an empty interface type:\n%s\nwant:\n%s", got, want)
	}
}

func TestSpellEmptyInterfaceAsAnyRejectsSourceThatDoesNotParse(t *testing.T) {
	if _, err := spellEmptyInterfaceAsAny("broken.go", []byte("package p\n\nfunc {")); err == nil {
		t.Fatal("unparsable source returned no error")
	}
}
