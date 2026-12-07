package runtime

import (
	"context"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	mutationsql "github.com/eleven-am/golem/go/internal/mutation/sql"

	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/jmoiron/sqlx"
)

func executeScalarMutationProgram(ctx context.Context, database *sqlx.DB, provider policyir.Provider, registry *schema.Registry, model policyir.ModelID, binding *executionBinding, program mutationsql.Program) (scalarMutationExecution, error) {
	var faults providerfault.Classifier
	switch provider {
	case policyir.ProviderSQLite:
		faults = testproviders.SQLite()
	case policyir.ProviderPostgreSQL:
		faults = testproviders.PostgreSQL()
	}
	limits, _ := normalizeMutationLimits(MutationLimits{})
	return executeScalarMutationProgramConfigured(ctx, database, provider, registry, model, binding, program, executionMutationConfig{enabled: true, provider: provider, limits: limits, faults: faults}, nil)
}
