package golem

import (
	"fmt"
	"math"
)

// TextSearchOptions holds the options of a generated TextSearch<Index>With
// method beyond the query and take. The zero value searches like the plain
// TextSearch<Index> method.
type TextSearchOptions[M any] struct {
	// AllTerms requires every parsed term to occur in at least one indexed
	// field; phrases and prefixes count as one term each. When false, terms are
	// OR-joined.
	AllTerms bool
	// Where narrows the candidate rows; the predicates are combined with AND.
	// Nil applies no extra filter.
	Where []Predicate[M]
	// OrderBy sorts all matches by model fields, then by primary key, before
	// take is applied, with no relevance cutoff. When empty, matches are sorted
	// by score, highest first, then by primary key.
	OrderBy []OrderTerm[M]
	// Select limits the hydrated fields, as the TextSearch<Index>Select form
	// does. Nil hydrates the complete row.
	Select Projection[M]
}

// FullTextResult is one authorized model row and its provider-relative search
// score. Higher scores rank before lower scores; scores are not portable
// across providers, indexes, or corpus revisions.
type FullTextResult[M any] struct {
	row   Row[M]
	score float64
}

// Row returns the authorized and masked model row.
func (result FullTextResult[M]) Row() Row[M] { return cloneRow(result.row) }

// Score returns the provider-relative full-text rank.
func (result FullTextResult[M]) Score() float64 { return result.score }

// RuntimeFullTextResult builds a FullTextResult from an authorized row and its
// score, failing for a row without a model or a NaN or infinite score. It is
// called by the Golem runtime; applications do not call it directly.
func RuntimeFullTextResult[M any](row Row[M], score float64) (FullTextResult[M], error) {
	if row.model == (ModelID{}) || math.IsNaN(score) || math.IsInf(score, 0) {
		return FullTextResult[M]{}, fmt.Errorf("full-text result: invalid row or score")
	}
	return FullTextResult[M]{row: cloneRow(row), score: score}, nil
}

// RuntimeFullTextRowFromResult converts one result to the ordinary authorized
// row transport used by generated GraphQL bindings.
func RuntimeFullTextRowFromResult[M any](result FullTextResult[M]) (RuntimeModelRow, error) {
	if result.row.identity == nil {
		return RuntimeModelRow{}, fmt.Errorf("full-text result: row identity is unavailable")
	}
	return RuntimeModelRowFromTyped(result.row), nil
}
