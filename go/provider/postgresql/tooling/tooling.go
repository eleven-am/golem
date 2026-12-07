package tooling

import (
	providertooling "github.com/eleven-am/golem/go/internal/provider/tooling"
	"github.com/eleven-am/golem/go/provider"
	engine "github.com/eleven-am/golem/go/provider/postgresql/internal/engine"
)

func New() provider.Tooling { return provider.Tooling(providertooling.New(engine.NewTooling())) }
