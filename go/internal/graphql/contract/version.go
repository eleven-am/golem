package contract

import (
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/pagecontract"
)

const ABIVersion = ir.KeysetGraphQLABIVersion

const (
	DefaultPageSize    uint32 = pagecontract.DefaultItems
	DefaultMaxPageSize uint32 = pagecontract.DefaultFetch
)
