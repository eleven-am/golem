package sql

import (
	"strings"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	policysql "github.com/eleven-am/golem/go/internal/policy/sql"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
	readplan "github.com/eleven-am/golem/go/internal/read/plan"
)

type boundaryPresence uint8

const (
	boundaryDynamic boundaryPresence = iota
	boundaryNull
	boundaryPresent
)

type boundaryOperand struct {
	expression   string
	presence     boundaryPresence
	rootRequired bool
}

type boundaryComparison struct {
	equal string
	after string
}

func renderValueSeek(plan readplan.Plan, seek readir.Seek, registry *schema.Registry, dialect policysql.Dialect, columns map[policyir.FieldID]string, offset int) (string, []any, error) {
	resolver := policysql.SchemaResolver(registry)
	byField := make(map[policyir.FieldID]readir.SeekComponent)
	for _, component := range seek.Components() {
		byField[component.FieldID()] = component
	}
	orders := plan.OrderBy()
	required := make(map[policyir.FieldID]bool)
	for _, field := range plan.Fields() {
		required[field.FieldID()] = hasNonNullOrderValue(field)
	}
	positions := make([]boundaryOperand, len(orders))
	var args []any
	for index, order := range orders {
		component, present := byField[order.FieldID()]
		if !present {
			return "", nil, fail(CodeInput, plan.ModelID(), order.FieldID(), "seek boundary is missing an order field", nil)
		}
		value, hasValue := component.Value()
		if !hasValue {
			positions[index] = boundaryOperand{presence: boundaryNull}
			continue
		}
		field, present := resolver.Field(dialect.Provider(), plan.ModelID(), order.FieldID())
		if !present {
			return "", nil, fail(CodeSchema, plan.ModelID(), order.FieldID(), "seek field is absent", nil)
		}
		encoded, err := policysql.EncodeOperand(dialect, resolver, value, field.Type)
		if err != nil {
			return "", nil, fail(CodeRender, plan.ModelID(), order.FieldID(), "seek value did not encode", err)
		}
		args = append(args, encoded)
		positions[index] = boundaryOperand{expression: dialect.Placeholder(offset + len(args)), presence: boundaryPresent, rootRequired: required[order.FieldID()]}
	}
	boundary := orderedBoundary(orders, columns, positions, dialect.Provider(), logicalTypesByField(plan.Fields()), false, false)
	if boundary == "" {
		return "", nil, fail(CodeRender, plan.ModelID(), policyir.FieldID{}, "seek boundary is empty", nil)
	}
	return boundary, args, nil
}

func cursorBoundary(orders []readir.Order, roots map[policyir.FieldID]string, cursors []string, provider policyir.Provider, logicalTypes map[policyir.FieldID]compilerir.LogicalTypeIR, reverse bool) string {
	positions := make([]boundaryOperand, len(cursors))
	for index, expression := range cursors {
		positions[index] = boundaryOperand{expression: expression, presence: boundaryDynamic}
	}
	return orderedBoundary(orders, roots, positions, provider, logicalTypes, reverse, true)
}

func orderedBoundary(orders []readir.Order, roots map[policyir.FieldID]string, positions []boundaryOperand, provider policyir.Provider, logicalTypes map[policyir.FieldID]compilerir.LogicalTypeIR, reverse, inclusive bool) string {
	if len(orders) == 0 || len(orders) != len(positions) {
		return ""
	}
	if tuple := orderedTupleBoundary(orders, roots, positions, provider, logicalTypes, reverse, inclusive); tuple != "" {
		return tuple
	}
	terms := make([]string, 0, len(orders)+1)
	equalPrefix := make([]string, 0, len(orders))
	for index, order := range orders {
		rawRoot := roots[order.FieldID()]
		position := positions[index]
		if rawRoot == "" || position.presence != boundaryNull && position.expression == "" {
			return ""
		}
		root := portableOrderOperand(provider, logicalTypes[order.FieldID()], rawRoot)
		if position.presence != boundaryNull {
			position.expression = portableOrderOperand(provider, logicalTypes[order.FieldID()], position.expression)
		}
		direction := order.Direction()
		if reverse {
			if direction == readir.Ascending {
				direction = readir.Descending
			} else {
				direction = readir.Ascending
			}
		}
		comparison := compareOrderedBoundary(root, position, direction)
		parts := append(append([]string(nil), equalPrefix...), comparison.after)
		terms = append(terms, "("+strings.Join(parts, " AND ")+")")
		equalPrefix = append(equalPrefix, comparison.equal)
	}
	if inclusive {
		terms = append(terms, "("+strings.Join(equalPrefix, " AND ")+")")
	}
	return strings.Join(terms, " OR ")
}

func orderedTupleBoundary(orders []readir.Order, roots map[policyir.FieldID]string, positions []boundaryOperand, provider policyir.Provider, logicalTypes map[policyir.FieldID]compilerir.LogicalTypeIR, reverse, inclusive bool) string {
	direction := orders[0].Direction()
	left, right := make([]string, len(orders)), make([]string, len(orders))
	for index, order := range orders {
		position := positions[index]
		root := roots[order.FieldID()]
		if order.Direction() != direction || position.presence != boundaryPresent || !position.rootRequired || position.expression == "" || root == "" {
			return ""
		}
		left[index] = root
		if provider != policyir.ProviderSQLite {
			left[index] = portableOrderOperand(provider, logicalTypes[order.FieldID()], root)
		}
		right[index] = portableOrderOperand(provider, logicalTypes[order.FieldID()], position.expression)
	}
	operator := ">"
	if (direction == readir.Descending) != reverse {
		operator = "<"
	}
	if inclusive {
		operator += "="
	}
	if len(left) == 1 {
		return left[0] + " " + operator + " " + right[0]
	}
	return "(" + strings.Join(left, ", ") + ") " + operator + " (" + strings.Join(right, ", ") + ")"
}

func compareOrderedBoundary(root string, position boundaryOperand, direction readir.SortDirection) boundaryComparison {
	if position.presence == boundaryNull {
		after := "FALSE"
		if direction == readir.Ascending {
			after = root + " IS NOT NULL"
		}
		return boundaryComparison{equal: root + " IS NULL", after: after}
	}
	if position.presence == boundaryPresent {
		after := "(" + root + " IS NULL OR " + root + " < " + position.expression + ")"
		if direction == readir.Ascending {
			after = "(" + root + " IS NOT NULL AND " + root + " > " + position.expression + ")"
		}
		return boundaryComparison{equal: root + " = " + position.expression, after: after}
	}
	value := position.expression
	equal := "((" + root + " IS NULL AND " + value + " IS NULL) OR " + root + " = " + value + ")"
	after := "(" + value + " IS NOT NULL AND (" + root + " IS NULL OR (" + root + " IS NOT NULL AND " + root + " < " + value + ")))"
	if direction == readir.Ascending {
		after = "((" + value + " IS NULL AND " + root + " IS NOT NULL) OR (" + value + " IS NOT NULL AND " + root + " IS NOT NULL AND " + root + " > " + value + "))"
	}
	return boundaryComparison{equal: equal, after: after}
}
