package brokendependency

import "github.com/eleven-am/golem/go/internal/tooling/compiler/methods/testdata/brokendependency/split"

type Item struct {
	ID int64
}

var _ = split.Value
