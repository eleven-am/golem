// Package pagecontract owns the protocol ceilings shared by page declaration,
// immutable resolver-batch construction, and continuation admission. Operation
// declarations may impose tighter budgets.
package pagecontract

const (
	// DefaultItems is the default number of rows requested from a generated list.
	DefaultItems = 50
	// DefaultFetch bounds fetched rows for a generated list, including lookahead.
	DefaultFetch       = 500
	MaxItems           = 1000
	MaxCandidates      = 10000
	MaxCheckpointBytes = 2048
	MaxTokenBytes      = 8192
)
