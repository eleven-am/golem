package operation

import (
	"reflect"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestEncodeNullableComputedScalarPointers(t *testing.T) {
	decimal, err := golem.ParseDecimal("12.5")
	if err != nil {
		t.Fatal(err)
	}
	date, err := golem.ParseDate("2024-02-29")
	if err != nil {
		t.Fatal(err)
	}
	clock, err := golem.ParseTime("12:34:56.123456")
	if err != nil {
		t.Fatal(err)
	}
	document, err := golem.NewJSONDocument[any]([]byte(`{"n":1}`))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		value any
	}{
		{"Boolean", false},
		{"Int", int32(0)},
		{"Float", 1.25},
		{"String", ""},
		{"BigInt", int64(9007199254740993)},
		{"Decimal", decimal},
		{"UUID", golem.UUID{1}},
		{"Date", date},
		{"Time", clock},
		{"DateTime", time.Date(2024, 2, 29, 11, 34, 56, 123456000, time.UTC)},
		{"Bytes", []byte{0, 1, 2}},
		{"JSON", document},
	}
	compiler := &Compiler{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			typ := compilerir.GraphQLTypeIR{Kind: compilerir.GraphQLTypeScalar, Name: test.name, Nullable: true}
			value := reflect.ValueOf(test.value)
			pointer := reflect.New(value.Type())
			pointer.Elem().Set(value)
			want, err := encodeComputedScalar(test.name, test.value)
			if err != nil {
				t.Fatal(err)
			}
			got, failures, err := compiler.encodeComputedValuePartial(t.Context(), typ, pointer.Interface(), nil, nil, nil)
			if err != nil || len(failures) != 0 || !reflect.DeepEqual(got, want) {
				t.Fatalf("pointer value = (%#v, %v, %v), want %#v and no errors", got, failures, err, want)
			}
			null := reflect.Zero(pointer.Type()).Interface()
			got, failures, err = compiler.encodeComputedValuePartial(t.Context(), typ, null, nil, nil, nil)
			if err != nil || len(failures) != 0 || got != nil {
				t.Fatalf("nil pointer = (%#v, %v, %v), want null and no errors", got, failures, err)
			}
		})
	}
}

func TestComputedJSONNullHonorsResultNullability(t *testing.T) {
	document, err := golem.NewJSONDocument[any]([]byte("null"))
	if err != nil {
		t.Fatal(err)
	}
	compiler := &Compiler{}
	typ := compilerir.GraphQLTypeIR{Kind: compilerir.GraphQLTypeScalar, Name: "JSON"}
	if _, _, err := compiler.encodeComputedValuePartial(t.Context(), typ, document, nil, nil, nil); err == nil {
		t.Fatal("non-null computed JSON accepted a literal null")
	}
	typ.Nullable = true
	if value, failures, err := compiler.encodeComputedValuePartial(t.Context(), typ, &document, nil, nil, nil); err != nil || len(failures) != 0 || value != nil {
		t.Fatalf("nullable computed JSON literal null = (%#v, %v, %v)", value, failures, err)
	}
}
