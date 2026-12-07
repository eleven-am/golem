package main

import (
	"github.com/eleven-am/golem/go/internal/provider/tooling"
	postgresqltooling "github.com/eleven-am/golem/go/provider/postgresql/tooling"
	sqlitetooling "github.com/eleven-am/golem/go/provider/sqlite/tooling"
)

func sqliteTooling() tooling.Backend     { return tooling.Handle(sqlitetooling.New()).Backend() }
func postgresqlTooling() tooling.Backend { return tooling.Handle(postgresqltooling.New()).Backend() }
