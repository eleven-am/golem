package golem

// SemanticIndexProgress counts tracked shadow rows for an index. Ready,
// Pending and Failed count rows in the current embedding space. Outdated
// counts tracked rows from another embedding space, regardless of status.
// Untracked source rows are absent from these counts, so zero Pending does
// not establish that backfill is complete.
type SemanticIndexProgress struct {
	Ready    int64
	Pending  int64
	Failed   int64
	Outdated int64
}
