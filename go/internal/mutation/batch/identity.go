package batch

import (
	"encoding/binary"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
)

func (context renderContext) identitiesWhere(identities [][]any, offset int) (string, []Binding, error) {
	if len(identities) == 0 {
		return "", nil, fail(CodeSet, context.modelID(), policyir.FieldID{}, "identity chunk is empty", nil)
	}
	bindings := make([]Binding, 0, len(identities)*len(context.primary))
	rows := make([]string, len(identities))
	for rowIndex, values := range identities {
		if len(values) != len(context.primary) {
			return "", nil, fail(CodeSet, context.modelID(), policyir.FieldID{}, "captured identity width changed", nil)
		}
		parts := make([]string, len(values))
		for index, value := range values {
			field, _ := context.resolver.Field(context.provider, context.modelID(), context.primary[index])
			bindings = append(bindings, Binding{value: value})
			parts[index] = context.qualified(field.Column) + " = " + context.dialect.Placeholder(offset+len(bindings))
		}
		rows[rowIndex] = "(" + strings.Join(parts, " AND ") + ")"
	}
	return identityDisjunction(rows), bindings, nil
}

// SQLite's expression-depth limit applies even when the parameter chunk is
// legal, and embedding a linear disjunction in a dependent join's WHERE consumes
// further depth. Balance only the Boolean structure: each leaf is still one
// complete identity tuple and bindings retain their original row/component order.
func identityDisjunction(rows []string) string {
	var output strings.Builder
	var write func([]string)
	write = func(parts []string) {
		if len(parts) <= 2 {
			output.WriteString(strings.Join(parts, " OR "))
			return
		}
		middle := len(parts) / 2
		output.WriteByte('(')
		write(parts[:middle])
		output.WriteString(") OR (")
		write(parts[middle:])
		output.WriteByte(')')
	}
	write(rows)
	return output.String()
}

func (context renderContext) encodedPrimary(row mutationdecode.Row) ([]any, string, error) {
	values := make([]any, len(context.primary))
	var key strings.Builder
	for index, fieldID := range context.primary {
		cell, ok := row.Cell(fieldID)
		if !ok || cell.IsNull() {
			return nil, "", fail(CodeSet, context.modelID(), fieldID, "captured primary-key component is absent or NULL", nil)
		}
		value, ok := cell.PolicyValue()
		if !ok {
			return nil, "", fail(CodeSet, context.modelID(), fieldID, "captured primary-key component has no exact value", nil)
		}
		field, ok := context.resolver.Field(context.provider, context.modelID(), fieldID)
		if !ok {
			return nil, "", fail(CodeSchema, context.modelID(), fieldID, "primary-key physical field is absent", nil)
		}
		encoded, err := context.encode(value, field.Type)
		if err != nil {
			return nil, "", fail(CodeSet, context.modelID(), fieldID, "captured primary-key value cannot be encoded", err)
		}
		values[index] = encoded
		appendKey(&key, encoded)
	}
	return values, key.String(), nil
}

func appendKey(builder *strings.Builder, value any) {
	builder.WriteString(reflect.TypeOf(value).String())
	builder.WriteByte(0)
	var data [8]byte
	switch typed := value.(type) {
	case bool:
		if typed {
			builder.WriteByte(1)
		} else {
			builder.WriteByte(0)
		}
	case int16:
		binary.BigEndian.PutUint16(data[:2], uint16(typed))
		builder.Write(data[:2])
	case int32:
		binary.BigEndian.PutUint32(data[:4], uint32(typed))
		builder.Write(data[:4])
	case int64:
		binary.BigEndian.PutUint64(data[:], uint64(typed))
		builder.Write(data[:])
	case float32:
		binary.BigEndian.PutUint32(data[:4], math.Float32bits(typed))
		builder.Write(data[:4])
	case float64:
		binary.BigEndian.PutUint64(data[:], math.Float64bits(typed))
		builder.Write(data[:])
	case string:
		binary.BigEndian.PutUint64(data[:], uint64(len(typed)))
		builder.Write(data[:])
		builder.WriteString(typed)
	case []byte:
		binary.BigEndian.PutUint64(data[:], uint64(len(typed)))
		builder.Write(data[:])
		builder.Write(typed)
	case time.Time:
		builder.WriteString(typed.UTC().Format(time.RFC3339Nano))
	default:
		builder.WriteString(fmt.Sprintf("%v", typed))
	}
	builder.WriteByte(0xff)
}
