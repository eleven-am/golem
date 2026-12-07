package physical

import "strings"

func QuoteIdentifier(name PhysicalName) string {
	return `"` + strings.ReplaceAll(string(name), `"`, `""`) + `"`
}

func QualifiedIdentifier(namespace, name PhysicalName) string {
	return QuoteIdentifier(namespace) + "." + QuoteIdentifier(name)
}
