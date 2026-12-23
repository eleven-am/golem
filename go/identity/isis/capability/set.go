// Package capability defines the set of capabilities a caller holds in an
// application.
//
// An application declares its capabilities as constants of type Set, one bit
// each:
//
//	const (
//		Use capability.Set = 1 << iota
//		Read
//		Operate
//	)
//
// A Set is an unsigned integer so that it can be a field of a Golem actor,
// which must be immutable and usable in a policy cache key. The package
// imports nothing, so an application's schema package can use it without
// loading the isis SDK.
package capability

// Set is a set of capabilities, one bit per capability. The zero Set is
// empty. Combine sets with |.
type Set uint64

// Has reports whether set holds every capability in wanted. It is true for an
// empty wanted.
func (set Set) Has(wanted Set) bool {
	return set&wanted == wanted
}
