package runtime

import "fmt"

// AnalyticsLimits bounds aggregate, group and scoped queries. A zero field selects
// its default. A negative value, or one above the field's hard maximum, fails
// Open. A request over a limit is refused with CodeBadUserInput.
type AnalyticsLimits struct {
	// MaxMeasures is the most measures one request may compute. Default 64,
	// maximum 256.
	MaxMeasures int
	// MaxDimensions is the most grouping dimensions one request may use. Default 16,
	// maximum 64.
	MaxDimensions int
	// MaxRelationDepth is the most relation hops one analytics request may follow.
	// Default 4, maximum 8.
	MaxRelationDepth int
	// MaxContributionRows is the most source rows one analytics or scoped statement
	// may aggregate. Default 1,000,000, maximum 10,000,000.
	MaxContributionRows int
	// MaxIntermediateGroups is the most intermediate groups one analytics or scoped
	// statement may form. Default 250,000, maximum 1,000,000.
	MaxIntermediateGroups int
	// MaxProgrammaticGroups is the most result rows, and the largest take, for an
	// analytics request made through a Go client or for a scoped query. Default
	// 100,000, maximum 1,000,000.
	MaxProgrammaticGroups int
	// MaxScopedJoins is the most joins one scoped query may declare. Default 16,
	// maximum 64.
	MaxScopedJoins int
	// MaxScopedSelections is the most selections one scoped query may declare.
	// Default 128, maximum 512.
	MaxScopedSelections int
	// MaxScopedPredicateNodes is the most predicate nodes one scoped query may
	// contain. Default 2,048, maximum 8,192.
	MaxScopedPredicateNodes int
}

type normalizedAnalyticsLimits AnalyticsLimits

func normalizeAnalyticsLimits(value AnalyticsLimits) (normalizedAnalyticsLimits, error) {
	type limit struct {
		name       string
		value      *int
		defaultVal int
		hardMax    int
	}
	limits := []limit{
		{"MaxMeasures", &value.MaxMeasures, 64, 256},
		{"MaxDimensions", &value.MaxDimensions, 16, 64},
		{"MaxRelationDepth", &value.MaxRelationDepth, 4, 8},
		{"MaxContributionRows", &value.MaxContributionRows, 1_000_000, 10_000_000},
		{"MaxIntermediateGroups", &value.MaxIntermediateGroups, 250_000, 1_000_000},
		{"MaxProgrammaticGroups", &value.MaxProgrammaticGroups, 100_000, 1_000_000},
		{"MaxScopedJoins", &value.MaxScopedJoins, 16, 64},
		{"MaxScopedSelections", &value.MaxScopedSelections, 128, 512},
		{"MaxScopedPredicateNodes", &value.MaxScopedPredicateNodes, 2_048, 8_192},
	}
	for _, item := range limits {
		if *item.value < 0 {
			return normalizedAnalyticsLimits{}, fmt.Errorf("analytics limit %s cannot be negative", item.name)
		}
		if *item.value == 0 {
			*item.value = item.defaultVal
		}
		if *item.value > item.hardMax {
			return normalizedAnalyticsLimits{}, fmt.Errorf("analytics limit %s exceeds hard maximum %d", item.name, item.hardMax)
		}
	}
	return normalizedAnalyticsLimits(value), nil
}
