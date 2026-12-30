package postgresql

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	fulltextstorage "github.com/eleven-am/golem/go/internal/fulltext/storage"
	"github.com/eleven-am/golem/go/internal/migration"
	migrationfailpoint "github.com/eleven-am/golem/go/internal/migration/failpoint"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/provider/postgreslock"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	"github.com/jmoiron/sqlx"
)

// IncrementalPlan is immutable provider-generated PostgreSQL DDL for one
// reviewed migration entry. SQL is exposed for review, never accepted as input.
type IncrementalPlan struct {
	MigrationID migration.MigrationID
	steps       []incrementalStep
}

type incrementalStep struct {
	statement     string
	backfill      migration.OperationID
	correction    migration.OperationID
	postcondition *generatedPostcondition
}

type generatedPostconditionKind uint8

const (
	postconditionNoNulls generatedPostconditionKind = iota + 1
	postconditionConcurrencyExactlyOne
)

type generatedPostcondition struct {
	operation migration.OperationID
	namespace physical.PhysicalName
	table     physical.PhysicalName
	column    physical.PhysicalName
	kind      generatedPostconditionKind
}

func (condition generatedPostcondition) predicate() (string, error) {
	switch condition.kind {
	case postconditionNoNulls:
		return physical.QuoteIdentifier(condition.column) + " IS NULL", nil
	case postconditionConcurrencyExactlyOne:
		return physical.QuoteIdentifier(condition.column) + " IS DISTINCT FROM 1", nil
	default:
		return "", fmt.Errorf("unknown generated invariant kind")
	}
}

// SQL renders the reviewed artifact. Companion seams appear as deterministic
// comments: their bytes live in the separately checksummed companion file and
// are never copied into, or accepted from, this artifact.
func (plan IncrementalPlan) SQL() string {
	var builder strings.Builder
	for _, step := range plan.steps {
		switch {
		case step.correction != "":
			builder.WriteString("-- golem reviewed data correction " + string(step.correction) + "\n")
		case step.backfill != "":
			builder.WriteString("-- golem reviewed backfill companion " + string(step.backfill) + "\n")
		case step.postcondition != nil:
			builder.WriteString("-- golem generated postcondition " + string(step.postcondition.operation) + "\n")
		default:
			builder.WriteString(step.statement + ";\n")
		}
	}
	return builder.String()
}

// PlanIncremental lowers an already reviewed semantic migration entry. It does
// not invent casts, transforms, rebuilds, manual SQL, or autocommit phases.
func (provider *Provider) PlanIncremental(entry migration.ManifestEntry) (IncrementalPlan, error) {
	return provider.planIncremental(entry)
}

func reviewedInitial(entry migration.ManifestEntry) (reviewedInitialSnapshot, error) {
	plan, err := reviewedEntryPlan(entry)
	if err != nil {
		return reviewedInitialSnapshot{}, err
	}
	if !plan.Initial {
		return reviewedInitialSnapshot{}, fmt.Errorf("reviewed initial snapshot lacks the exact sealed operation graph")
	}
	return reviewedInitialSnapshot{schema: entry.AfterSnapshot}, nil
}

func reviewedEntryPlan(entry migration.ManifestEntry) (migration.Plan, error) {
	return migration.ReviewedEntryPlan(entry)
}

func reviewedEntrySnapshots(entry migration.ManifestEntry) (reviewedSnapshot, reviewedSnapshot, error) {
	if _, err := reviewedEntryPlan(entry); err != nil {
		return reviewedSnapshot{}, reviewedSnapshot{}, err
	}
	return reviewedSnapshot{schema: entry.BeforeSnapshot}, reviewedSnapshot{schema: entry.AfterSnapshot}, nil
}

// ApplyMigration verifies immutable history and applies exactly the next
// reviewed entry. It never skips or batches ledger entries.
func (provider *Provider) ApplyMigration(ctx context.Context, database *sqlx.DB, manifest migration.Manifest, files map[string][]byte) error {
	return provider.applyMigration(ctx, database, manifest, files)
}

// RenderMigration returns the exact provider DDL reviewed for one sealed typed
// entry. Historical snapshots are reachable only through this entry-bound
// seam; the public RenderInitial surface remains current-format-only.
func (provider *Provider) RenderMigration(entry migration.ManifestEntry) (Script, error) {
	semantic, err := reviewedEntryPlan(entry)
	if err != nil {
		return Script{}, err
	}
	if semantic.Initial {
		reviewed, reviewErr := reviewedInitial(entry)
		if reviewErr != nil {
			return Script{}, reviewErr
		}
		return provider.renderReviewedInitialSnapshot(reviewed)
	}
	plan, err := provider.planIncremental(entry)
	if err != nil {
		return Script{}, err
	}
	return Script{raw: plan.SQL()}, nil
}

// ReadLedger returns the exact ordered PostgreSQL migration chain.
func (*Provider) ReadLedger(ctx context.Context, database *sqlx.DB) ([]migration.LedgerEntry, error) {
	return new(Provider).ReadLedgerForSchema(ctx, database, systemSchema())
}

// ReadLedgerForSchema reads the ledger identified by the selected generated
// physical schema, including its exact namespace. Runtime startup must use this
// path rather than assuming the provider's default namespace.
func (*Provider) ReadLedgerForSchema(ctx context.Context, database *sqlx.DB, system physical.SystemSchema) ([]migration.LedgerEntry, error) {
	if database == nil {
		return nil, fmt.Errorf("postgresql ledger: database is nil")
	}
	exists, err := postgresqlLedgerExists(ctx, database, system)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []migration.LedgerEntry{}, nil
	}
	return readPostgreSQLLedger(ctx, database, system)
}

func (provider *Provider) planIncremental(entry migration.ManifestEntry) (IncrementalPlan, error) {
	if migration.IsDataCorrection(entry) {
		return planPostgreSQLCorrection(entry)
	}
	semantic, err := migration.DiffReviewed(entry.BeforeSnapshot, entry.AfterSnapshot)
	if err != nil {
		return IncrementalPlan{}, fmt.Errorf("postgresql migration %s semantic diff: %w", entry.ID, err)
	}
	if semantic.Initial {
		return IncrementalPlan{}, fmt.Errorf("postgresql migration %s is an initial bootstrap, not an incremental entry", entry.ID)
	}
	if semantic.Provider != ir.PostgreSQL || semantic.BeforeFingerprint != entry.BeforePhysical || semantic.AfterFingerprint != entry.AfterPhysical ||
		!reflect.DeepEqual(semantic.Operations, entry.Operations) || !reflect.DeepEqual(semantic.Phases, entry.Phases) {
		return IncrementalPlan{}, fmt.Errorf("postgresql migration %s operation graph differs from embedded snapshots", entry.ID)
	}
	if err := migration.ValidatePlan(semantic, entry.Approvals); err != nil {
		return IncrementalPlan{}, fmt.Errorf("postgresql migration %s invalid reviewed plan: %w", entry.ID, err)
	}
	before, err := physical.NormalizeHistorical(entry.BeforeSnapshot)
	if err != nil {
		return IncrementalPlan{}, err
	}
	after, err := physical.NormalizeHistorical(entry.AfterSnapshot)
	if err != nil {
		return IncrementalPlan{}, err
	}
	historicalV1 := before.Version == 1 && before.CanonicalVersion == 1 && after.Version == 1 && after.CanonicalVersion == 1
	if historicalV1 {
		if len(entry.Manual) != 0 {
			return IncrementalPlan{}, fmt.Errorf("postgresql migration %s manual companions are unsupported by the retained v1 runner", entry.ID)
		}
		if len(before.Extensions) != 0 || len(after.Extensions) != 0 {
			return IncrementalPlan{}, fmt.Errorf("postgresql migration %s provider extensions are outside the retained v1 transactional baseline", entry.ID)
		}
	} else if err := validatePostgreSQLCompanions(entry, semantic.Operations); err != nil {
		return IncrementalPlan{}, err
	}
	for _, phase := range semantic.Phases {
		if phase.Mode != migration.Transactional {
			return IncrementalPlan{}, fmt.Errorf("postgresql migration %s phase %d is not transactional", entry.ID, phase.Ordinal)
		}
	}
	for _, operation := range semantic.Operations {
		if operation.Mode != migration.Transactional || operation.Transform != nil {
			return IncrementalPlan{}, fmt.Errorf("postgresql migration %s operation %s requires unsupported transaction or transform semantics", entry.ID, operation.ID)
		}
		switch operation.Kind {
		case migration.RebuildTable, migration.ManualStep, migration.CreateNamespace, migration.BootstrapSystemSchema:
			return IncrementalPlan{}, fmt.Errorf("postgresql migration %s operation %s kind %s is outside the automatic transactional baseline", entry.ID, operation.ID, operation.Kind)
		}
		if historicalV1 && (operation.Kind == migration.AlterColumnType || operation.Kind == migration.BackfillColumn || operation.Kind == migration.ValidateConstraint) {
			return IncrementalPlan{}, fmt.Errorf("postgresql migration %s operation %s kind %s is outside the retained v1 automatic transactional baseline", entry.ID, operation.ID, operation.Kind)
		}
	}

	beforeTables := postgresqlTableMap(before.Tables)
	afterTables := postgresqlTableMap(after.Tables)
	owners, err := postgresqlOperationOwners(before, after, semantic.Operations)
	if err != nil {
		return IncrementalPlan{}, err
	}
	validateColumns := validatePostgreSQLColumnInventory
	if historicalV1 {
		validateColumns = validateHistoricalV1PostgreSQLColumnOrder
	}
	if err := validateColumns(beforeTables, afterTables, owners, semantic.Operations); err != nil {
		return IncrementalPlan{}, fmt.Errorf("postgresql migration %s: %w", entry.ID, err)
	}
	beforeExtensions := make(map[ir.ExtensionID]physical.Extension, len(before.Extensions))
	for _, extension := range before.Extensions {
		beforeExtensions[extension.ID] = extension
	}
	backfilled := map[ir.FieldID]bool{}
	for _, operation := range semantic.Operations {
		if operation.Kind == migration.BackfillColumn || operation.Kind == migration.InitializeConcurrencyColumn {
			backfilled[ir.FieldID(operation.ObjectID)] = true
		}
	}
	renderer := ddlRenderer{schema: after, tables: afterTables, beforeExtensions: beforeExtensions, backfilled: backfilled, formatUpgrade: reviewedPostgreSQLV1RepresentationTransition(before, after), renamedKeys: referencedKeyRenames(beforeTables, afterTables, owners, semantic.Operations)}
	plan := IncrementalPlan{MigrationID: entry.ID}
	if physical.HasRowVersion(after) && !physical.HasRowVersion(before) {
		plan.steps = append(plan.steps, incrementalStep{statement: renderRowVersion(after.System.Namespace.Name)})
	}
	refreshFullTextOwners, err := postgresqlChangedFullTextProjectionOwners(before, after, beforeTables, afterTables)
	if err != nil {
		return IncrementalPlan{}, err
	}
	deferredFullText, err := postgresqlDeferredNewFullTextExtensions(before, after, afterTables, semantic.Operations)
	if err != nil {
		return IncrementalPlan{}, err
	}
	refreshFullText := make(map[ir.ExtensionID]bool)
	for _, owner := range postgresqlSortedFullTextOwners(refreshFullTextOwners) {
		for _, extension := range postgresqlFullTextExtensions(before, owner) {
			refreshFullText[extension.ID] = true
			statements, dropErr := dropPostgreSQLFullTextExtension(before.Namespace.Name, extension, beforeTables[owner])
			if dropErr != nil {
				return IncrementalPlan{}, dropErr
			}
			for _, statement := range statements {
				plan.steps = append(plan.steps, incrementalStep{statement: statement})
			}
		}
		for _, extension := range postgresqlFullTextExtensions(after, owner) {
			refreshFullText[extension.ID] = true
		}
	}
	for _, operation := range semantic.Operations {
		extensionID := ir.ExtensionID(operation.ObjectID)
		if ((operation.Kind == migration.CreateProviderExtension || operation.Kind == migration.DropProviderExtension) && refreshFullText[extensionID]) || (operation.Kind == migration.CreateProviderExtension && deferredFullText[extensionID]) {
			continue
		}
		if operation.Kind == migration.BackfillColumn {
			plan.steps = append(plan.steps, incrementalStep{backfill: operation.ID})
			continue
		}
		if operation.Kind == migration.ValidateConstraint {
			condition, conditionErr := postgresqlGeneratedPostcondition(after, afterTables, owners, operation)
			if conditionErr != nil {
				return IncrementalPlan{}, fmt.Errorf("postgresql migration %s operation %s: %w", entry.ID, operation.ID, conditionErr)
			}
			if postgresqlConcurrencyOperation(after, operation) {
				condition.kind = postconditionConcurrencyExactlyOne
			}
			plan.steps = append(plan.steps, incrementalStep{postcondition: &condition})
			continue
		}
		statements, renderErr := renderer.incrementalOperation(operation, owners, beforeTables, afterTables)
		if renderErr != nil {
			return IncrementalPlan{}, fmt.Errorf("postgresql migration %s operation %s: %w", entry.ID, operation.ID, renderErr)
		}
		for _, statement := range statements {
			plan.steps = append(plan.steps, incrementalStep{statement: statement})
		}
	}
	postFullText := make(map[ir.ExtensionID]physical.Extension)
	for _, owner := range postgresqlSortedFullTextOwners(refreshFullTextOwners) {
		for _, extension := range postgresqlFullTextExtensions(after, owner) {
			postFullText[extension.ID] = extension
		}
	}
	for _, extension := range after.Extensions {
		if deferredFullText[extension.ID] {
			postFullText[extension.ID] = extension
		}
	}
	if len(postFullText) != 0 {
		plan.steps = append(plan.steps, incrementalStep{statement: renderPostgreSQLFullTextPrerequisite()})
	}
	postFullTextIDs := make([]ir.ExtensionID, 0, len(postFullText))
	for extensionID := range postFullText {
		postFullTextIDs = append(postFullTextIDs, extensionID)
	}
	sort.Slice(postFullTextIDs, func(i, j int) bool { return postFullTextIDs[i] < postFullTextIDs[j] })
	for _, extensionID := range postFullTextIDs {
		extension := postFullText[extensionID]
		owner := extension.Owner.ModelID
		statements, renderErr := renderPostgreSQLFullTextExtension(after.Namespace.Name, extension, afterTables[owner])
		if renderErr != nil {
			return IncrementalPlan{}, renderErr
		}
		backfill, backfillErr := renderPostgreSQLFullTextBackfill(after.Namespace.Name, extension, afterTables[owner])
		if backfillErr != nil {
			return IncrementalPlan{}, backfillErr
		}
		statements = append(statements, backfill...)
		for _, statement := range statements {
			plan.steps = append(plan.steps, incrementalStep{statement: statement})
		}
	}
	return plan, nil
}

func postgresqlDeferredNewFullTextExtensions(before, after physical.PhysicalSchema, afterTables map[ir.ModelID]physical.PhysicalTable, operations []migration.Operation) (map[ir.ExtensionID]bool, error) {
	previous := make(map[ir.ExtensionID]bool, len(before.Extensions))
	for _, extension := range before.Extensions {
		previous[extension.ID] = true
	}
	createPositions := make(map[ir.ExtensionID]int)
	addPositions := make(map[ir.FieldID]int)
	for position, operation := range operations {
		switch operation.Kind {
		case migration.CreateProviderExtension:
			createPositions[ir.ExtensionID(operation.ObjectID)] = position
		case migration.AddColumn:
			addPositions[ir.FieldID(operation.ObjectID)] = position
		}
	}
	result := make(map[ir.ExtensionID]bool)
	for _, extension := range after.Extensions {
		if extension.Kind != fulltextcontract.IndexKind || previous[extension.ID] {
			continue
		}
		createPosition, exists := createPositions[extension.ID]
		if !exists {
			continue
		}
		owner, exists := afterTables[extension.Owner.ModelID]
		if !exists {
			return nil, fmt.Errorf("postgresql full-text owner %s is absent", extension.Owner.ModelID)
		}
		columns, updateErr := fulltextstorage.UpdateColumns(extension, owner)
		if updateErr != nil {
			return nil, updateErr
		}
		for _, column := range columns {
			if addPosition, added := addPositions[column.ID]; added && addPosition > createPosition {
				result[extension.ID] = true
				break
			}
		}
	}
	return result, nil
}

func postgresqlChangedFullTextProjectionOwners(before, after physical.PhysicalSchema, beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable) (map[ir.ModelID]bool, error) {
	result := make(map[ir.ModelID]bool)
	afterExtensions := make(map[ir.ExtensionID]physical.Extension)
	for _, extension := range after.Extensions {
		if extension.Kind == fulltextcontract.IndexKind {
			afterExtensions[extension.ID] = extension
		}
	}
	for _, previous := range before.Extensions {
		current, exists := afterExtensions[previous.ID]
		if previous.Kind != fulltextcontract.IndexKind {
			continue
		}
		if !exists || current.Kind != fulltextcontract.IndexKind || previous.Owner.ModelID != current.Owner.ModelID {
			result[previous.Owner.ModelID] = true
			if exists && current.Kind == fulltextcontract.IndexKind {
				result[current.Owner.ModelID] = true
			}
			continue
		}
		beforeTable, beforeExists := beforeTables[previous.Owner.ModelID]
		afterTable, afterExists := afterTables[current.Owner.ModelID]
		if !beforeExists || !afterExists {
			continue
		}
		beforeProjection, beforeErr := fulltextstorage.ProjectOwner(previous, beforeTable)
		if beforeErr != nil {
			return nil, beforeErr
		}
		afterProjection, afterErr := fulltextstorage.ProjectOwner(current, afterTable)
		if afterErr != nil {
			return nil, afterErr
		}
		if !reflect.DeepEqual(beforeProjection, afterProjection) {
			result[current.Owner.ModelID] = true
		}
	}
	return result, nil
}

func postgresqlFullTextExtensions(schema physical.PhysicalSchema, owner ir.ModelID) []physical.Extension {
	result := make([]physical.Extension, 0)
	for _, extension := range schema.Extensions {
		if extension.Kind == fulltextcontract.IndexKind && extension.Owner.ModelID == owner {
			result = append(result, extension)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func postgresqlSortedFullTextOwners(values map[ir.ModelID]bool) []ir.ModelID {
	result := make([]ir.ModelID, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

// reviewedPostgreSQLV1RepresentationTransition identifies only the retained
// transitions whose operation graph may contain the frozen physical-v1
// text-plus-length-check to physical-v2 varchar representation change. The
// operation renderer still requires the exact text-to-varchar pair and the
// frozen migration graph/digests; this does not broaden SafeWidening.
func reviewedPostgreSQLV1RepresentationTransition(before, after physical.PhysicalSchema) bool {
	if before.Version != 1 || before.CanonicalVersion != 1 {
		return false
	}
	return after.Version == 2 && after.CanonicalVersion == 2 || after.Version == 3 && after.CanonicalVersion == 3
}

// validateHistoricalV1PostgreSQLColumnOrder is the exact go/v0.0.1 column
// ordering proof. Current generated-column detach/recreate semantics must not
// reinterpret a released v1 incremental entry.
func validateHistoricalV1PostgreSQLColumnOrder(beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable, owners map[migration.OperationID]ir.ModelID, operations []migration.Operation) error {
	for tableID, before := range beforeTables {
		after, exists := afterTables[tableID]
		if !exists {
			continue
		}
		retained := map[ir.FieldID]bool{}
		for _, column := range after.Columns {
			retained[column.ID] = true
		}
		actual := make([]ir.FieldID, 0, len(after.Columns))
		for _, column := range before.Columns {
			if retained[column.ID] {
				actual = append(actual, column.ID)
			}
		}
		for _, operation := range operations {
			if operation.Kind == migration.AddColumn && owners[operation.ID] == tableID {
				actual = append(actual, ir.FieldID(operation.ObjectID))
			}
		}
		if len(actual) != len(after.Columns) {
			return fmt.Errorf("table %s final column inventory cannot be represented by ALTER TABLE", tableID)
		}
		for index := range actual {
			if actual[index] != after.Columns[index].ID {
				return fmt.Errorf("table %s final column order requires a table rebuild", tableID)
			}
		}
	}
	return nil
}

func validatePostgreSQLCompanions(entry migration.ManifestEntry, operations []migration.Operation) error {
	byID := make(map[migration.OperationID]migration.Operation, len(operations))
	for _, operation := range operations {
		byID[operation.ID] = operation
	}
	bound := map[migration.OperationID]bool{}
	for _, companion := range entry.Manual {
		operation, exists := byID[companion.OperationID]
		if !exists || operation.Kind != migration.BackfillColumn || bound[companion.OperationID] {
			return fmt.Errorf("postgresql migration %s companion %s does not bind exactly one reviewed backfill", entry.ID, companion.OperationID)
		}
		owner, resolved := migration.BackfillOwner(entry.AfterSnapshot, ir.FieldID(operation.ObjectID))
		if !resolved || companion.Postcondition != migration.BackfillPostcondition(owner, ir.FieldID(operation.ObjectID)) {
			return fmt.Errorf("postgresql migration %s companion %s lacks the generated no-NULL postcondition", entry.ID, companion.OperationID)
		}
		bound[companion.OperationID] = true
	}
	for _, operation := range operations {
		if operation.Kind == migration.BackfillColumn && !bound[operation.ID] {
			return fmt.Errorf("postgresql migration %s backfill %s has no reviewed companion", entry.ID, operation.ID)
		}
	}
	return nil
}

func postgresqlGeneratedPostcondition(schema physical.PhysicalSchema, tables map[ir.ModelID]physical.PhysicalTable, owners map[migration.OperationID]ir.ModelID, operation migration.Operation) (generatedPostcondition, error) {
	table, exists := tables[owners[operation.ID]]
	if !exists {
		return generatedPostcondition{}, fmt.Errorf("postcondition target table is absent")
	}
	column, ok := postgresqlColumn(table, ir.FieldID(operation.ObjectID))
	if !ok {
		return generatedPostcondition{}, fmt.Errorf("postcondition target column is absent")
	}
	return generatedPostcondition{operation: operation.ID, namespace: schema.Namespace.Name, table: table.Name, column: column.Name, kind: postconditionNoNulls}, nil
}

func postgresqlConcurrencyOperation(schema physical.PhysicalSchema, operation migration.Operation) bool {
	field := ir.FieldID(operation.ObjectID)
	for _, table := range schema.Tables {
		if table.OptimisticConcurrency == nil || *table.OptimisticConcurrency != field {
			continue
		}
		column, exists := postgresqlColumn(table, field)
		return exists && !column.Nullable && column.Storage == (physical.StorageType{Kind: physical.StoragePostgreSQLBigInt}) && column.Default.Kind == physical.DefaultNone && column.Generated == nil && column.Collation == nil
	}
	return false
}

func (r ddlRenderer) incrementalOperation(operation migration.Operation, owners map[migration.OperationID]ir.ModelID, beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable) ([]string, error) {
	if operation.Kind == migration.RecordSchemaVersion {
		return nil, nil
	}
	if operation.Kind == migration.AddSystemObject {
		object, exists := postgresqlSystemObject(r.schema.System, ir.ObjectID(operation.ObjectID))
		if !exists || (!physical.IsDataIncarnationSystemObjectV1(object) && !physical.IsOutboxSystemObjectV1(object) && !physical.IsOutboxDeliverySystemObjectV1(object) && !physical.IsUpsertGuardSystemObjectV1(object)) {
			return nil, fmt.Errorf("system object %s is not registered", operation.ObjectID)
		}
		if physical.IsDataIncarnationSystemObjectV1(object) {
			return []string{renderDataIncarnation(r.schema.System.Namespace.Name, object.Name)}, nil
		}
		if physical.IsUpsertGuardSystemObjectV1(object) {
			return nil, nil
		}
		if physical.IsOutboxDeliverySystemObjectV1(object) {
			statements := renderOutboxDelivery(r.schema.System.Namespace.Name, object.Name)
			return append(statements, postgresqlOutboxDeliveryBackfill(r.schema.System)), nil
		}
		return renderOutbox(r.schema.System.Namespace.Name, object.Name), nil
	}
	if operation.Kind == migration.CreateProviderExtension {
		extension, exists := postgresqlExtension(r.schema.Extensions, ir.ExtensionID(operation.ObjectID))
		if !exists {
			return nil, fmt.Errorf("semantic extension target is absent")
		}
		var statements []string
		var err error
		preamble := []string(nil)
		if extension.Kind == fulltextcontract.IndexKind {
			owner, ownerExists := afterTables[extension.Owner.ModelID]
			if !ownerExists {
				return nil, fmt.Errorf("full-text extension owner is absent")
			}
			statements, err = renderPostgreSQLFullTextExtension(r.schema.Namespace.Name, extension, owner)
			if err == nil {
				var backfill []string
				backfill, err = renderPostgreSQLFullTextBackfill(r.schema.Namespace.Name, extension, owner)
				statements = append(statements, backfill...)
			}
			preamble = []string{renderPostgreSQLFullTextPrerequisite()}
		} else {
			statements, err = renderPostgreSQLSemanticExtension(r.schema.Namespace.Name, extension, false)
			preamble = []string{"CREATE EXTENSION IF NOT EXISTS vector"}
		}
		if err != nil {
			return nil, err
		}
		return append(preamble, statements...), nil
	}
	if operation.Kind == migration.DropProviderExtension {
		extension, exists := r.beforeExtensions[ir.ExtensionID(operation.ObjectID)]
		if !exists {
			return nil, fmt.Errorf("semantic extension target is absent")
		}
		if extension.Kind == fulltextcontract.IndexKind {
			owner, ownerExists := beforeTables[extension.Owner.ModelID]
			if !ownerExists {
				return nil, fmt.Errorf("full-text extension owner is absent")
			}
			if renamed, exists := afterTables[extension.Owner.ModelID]; exists {
				owner = renamed
			}
			return dropPostgreSQLFullTextExtension(r.schema.Namespace.Name, extension, owner)
		}
		descriptor, err := semanticstorage.Decode(extension)
		if err != nil {
			return nil, err
		}
		return []string{
			"DROP TABLE " + physical.QualifiedIdentifier(r.schema.Namespace.Name, physical.PhysicalName(string(descriptor.Storage)+"_vec")),
			"DROP TABLE " + physical.QualifiedIdentifier(r.schema.Namespace.Name, physical.PhysicalName(string(descriptor.Storage)+"_state")),
		}, nil
	}
	if operation.Kind == migration.UpgradeSemanticState {
		before, hadBefore := r.beforeExtensions[ir.ExtensionID(operation.ObjectID)]
		after, hasAfter := postgresqlExtension(r.schema.Extensions, ir.ExtensionID(operation.ObjectID))
		if !hadBefore || !hasAfter {
			return nil, fmt.Errorf("semantic extension target is absent")
		}
		return renderSemanticStateUpgrade(r.schema.Namespace.Name, before, after)
	}
	tableID, exists := owners[operation.ID]
	if !exists {
		return nil, fmt.Errorf("cannot resolve owning table")
	}
	before, hadBefore := beforeTables[tableID]
	after, hasAfter := afterTables[tableID]
	target := after
	if !hasAfter {
		target = before
	}
	switch operation.Kind {
	case migration.CreateTable:
		if !hasAfter {
			return nil, fmt.Errorf("create table target is absent")
		}
		created := after
		created.ForeignKeys = nil
		created.Indexes = nil
		statement, err := r.table(created)
		return oneStatement(statement, err)
	case migration.RenameTable:
		if !hadBefore || !hasAfter {
			return nil, fmt.Errorf("rename table target is absent")
		}
		return []string{fmt.Sprintf("ALTER TABLE %s RENAME TO %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, before.Name), physical.QuoteIdentifier(after.Name))}, nil
	case migration.DropTable:
		if !hadBefore {
			return nil, fmt.Errorf("drop table target is absent")
		}
		return []string{"DROP TABLE " + physical.QualifiedIdentifier(r.schema.Namespace.Name, before.Name)}, nil
	case migration.AddColumn:
		column, ok := postgresqlColumn(after, ir.FieldID(operation.ObjectID))
		if !ok || !hasAfter {
			return nil, fmt.Errorf("add column target is absent")
		}
		if column.Generated == nil && !column.Nullable && column.Default.Kind == physical.DefaultNone {
			if !r.backfilled[column.ID] {
				return nil, fmt.Errorf("required field %s has no reviewed default or generated value", column.ID)
			}
			column.Nullable = true
		}
		rendered, err := r.column(after, column)
		return oneStatement(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), rendered), err)
	case migration.InitializeConcurrencyColumn:
		column, ok := postgresqlColumn(after, ir.FieldID(operation.ObjectID))
		if !ok || !hasAfter || after.OptimisticConcurrency == nil || *after.OptimisticConcurrency != column.ID || column.Default.Kind != physical.DefaultNone {
			return nil, fmt.Errorf("initialize concurrency target is not the exact runtime-owned field")
		}
		return []string{fmt.Sprintf("UPDATE %s SET %s = 1", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), physical.QuoteIdentifier(column.Name))}, nil
	case migration.RenameColumn:
		old, oldOK := postgresqlColumn(before, ir.FieldID(operation.ObjectID))
		current, currentOK := postgresqlColumn(after, ir.FieldID(operation.ObjectID))
		if !oldOK || !currentOK {
			return nil, fmt.Errorf("rename column target is absent")
		}
		return []string{fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), physical.QuoteIdentifier(old.Name), physical.QuoteIdentifier(current.Name))}, nil
	case migration.AlterColumnType:
		old, oldOK := postgresqlColumn(before, ir.FieldID(operation.ObjectID))
		current, currentOK := postgresqlColumn(after, ir.FieldID(operation.ObjectID))
		if !oldOK || !currentOK || !hasAfter {
			return nil, fmt.Errorf("%s target is absent", migration.AlterColumnType)
		}
		formatRepresentation := r.formatUpgrade && old.Storage.Kind == physical.StoragePostgreSQLText && current.Storage.Kind == physical.StoragePostgreSQLVarchar
		if !migration.PostgreSQLAutomaticTypeTransition(old.Storage, current.Storage, formatRepresentation) {
			return nil, fmt.Errorf("%s for field %s is outside the closed value-preserving widening allowlist", migration.AlterColumnType, operation.ObjectID)
		}
		if operation.Risk != migration.RiskRewrite {
			return nil, fmt.Errorf("%s for field %s is not classified %s", migration.AlterColumnType, operation.ObjectID, migration.RiskRewrite)
		}
		if current.Generated != nil || old.Generated != nil {
			return nil, fmt.Errorf("%s for generated field %s requires the reviewed detach/recreate DAG", migration.AlterColumnType, operation.ObjectID)
		}
		if !formatRepresentation && (current.Collation != nil || old.Collation != nil) {
			return nil, fmt.Errorf("%s for field %s changes a collated column", migration.AlterColumnType, operation.ObjectID)
		}
		storage, err := renderStorage(current.Storage)
		if err != nil {
			return nil, err
		}
		return []string{fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE %s USING %s::%s", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), physical.QuoteIdentifier(current.Name), storage, physical.QuoteIdentifier(current.Name), storage)}, nil
	case migration.AlterColumnNullability:
		column, ok := postgresqlColumn(after, ir.FieldID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("alter nullability target is absent")
		}
		action := "SET NOT NULL"
		if column.Nullable {
			action = "DROP NOT NULL"
		}
		return []string{fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), physical.QuoteIdentifier(column.Name), action)}, nil
	case migration.SetColumnDefault:
		old, oldOK := postgresqlColumn(before, ir.FieldID(operation.ObjectID))
		current, currentOK := postgresqlColumn(after, ir.FieldID(operation.ObjectID))
		if !oldOK || !currentOK || current.Default.Kind == physical.DefaultNone {
			return nil, fmt.Errorf("set default target is absent or has no default")
		}
		return r.setColumnDefault(after, old, current)
	case migration.DropColumnDefault:
		old, oldOK := postgresqlColumn(before, ir.FieldID(operation.ObjectID))
		current, currentOK := postgresqlColumn(after, ir.FieldID(operation.ObjectID))
		if !oldOK || !currentOK || current.Default.Kind != physical.DefaultNone {
			return nil, fmt.Errorf("drop default target is absent or retains a default")
		}
		action := "DROP DEFAULT"
		if postgresqlIdentityDefault(old.Default) {
			action = "DROP IDENTITY"
		}
		return []string{fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), physical.QuoteIdentifier(current.Name), action)}, nil
	case migration.DropColumn:
		column, ok := postgresqlColumn(before, ir.FieldID(operation.ObjectID))
		if !ok || !hasAfter {
			return nil, fmt.Errorf("drop column target is absent")
		}
		return []string{fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), physical.QuoteIdentifier(column.Name))}, nil
	case migration.AddPrimaryKey, migration.AddUnique:
		key, ok := postgresqlKey(after, operation.Kind, operation.ObjectID)
		if !ok {
			return nil, fmt.Errorf("add key target is absent")
		}
		if r.renamedKeys[operation.ObjectID] {
			return nil, nil
		}
		kind := "UNIQUE"
		if operation.Kind == migration.AddPrimaryKey {
			kind = "PRIMARY KEY"
		}
		rendered, err := r.key(after, key, kind)
		return oneStatement(fmt.Sprintf("ALTER TABLE %s ADD %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), rendered), err)
	case migration.DropPrimaryKey, migration.DropUnique:
		key, ok := postgresqlKey(before, operation.Kind, operation.ObjectID)
		if !ok {
			return nil, fmt.Errorf("drop key target is absent")
		}
		if r.renamedKeys[operation.ObjectID] {
			addKind := migration.AddUnique
			if operation.Kind == migration.DropPrimaryKey {
				addKind = migration.AddPrimaryKey
			}
			renamed, renamedOK := postgresqlKey(after, addKind, operation.ObjectID)
			if !renamedOK {
				return nil, fmt.Errorf("renamed key target is absent")
			}
			return []string{fmt.Sprintf("ALTER TABLE %s RENAME CONSTRAINT %s TO %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, target.Name), physical.QuoteIdentifier(key.Name), physical.QuoteIdentifier(renamed.Name))}, nil
		}
		return []string{fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, target.Name), physical.QuoteIdentifier(key.Name))}, nil
	case migration.AddForeignKey:
		foreign, ok := postgresqlForeignKey(after, ir.ForeignKeyID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("add foreign key target is absent")
		}
		statement, err := r.foreignKey(after, foreign)
		return oneStatement(statement, err)
	case migration.DropForeignKey:
		foreign, ok := postgresqlForeignKey(before, ir.ForeignKeyID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("drop foreign key target is absent")
		}
		return []string{fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, target.Name), physical.QuoteIdentifier(foreign.Name))}, nil
	case migration.AddCheck:
		check, ok := postgresqlCheck(after, ir.CheckID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("add check target is absent")
		}
		expression, err := r.expression(after, check.Expression)
		return oneStatement(fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s)", physical.QualifiedIdentifier(r.schema.Namespace.Name, after.Name), physical.QuoteIdentifier(check.Name), expression), err)
	case migration.DropCheck:
		check, ok := postgresqlCheck(before, ir.CheckID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("drop check target is absent")
		}
		return []string{fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, target.Name), physical.QuoteIdentifier(check.Name))}, nil
	case migration.CreateIndex:
		index, ok := postgresqlIndex(after, ir.IndexID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("create index target is absent")
		}
		statement, err := r.index(after, index)
		return oneStatement(statement, err)
	case migration.DropIndex:
		index, ok := postgresqlIndex(before, ir.IndexID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("drop index target is absent")
		}
		return []string{"DROP INDEX " + physical.QualifiedIdentifier(r.schema.Namespace.Name, index.Name)}, nil
	case migration.RenameIndex:
		old, oldOK := postgresqlIndex(before, ir.IndexID(operation.ObjectID))
		current, currentOK := postgresqlIndex(after, ir.IndexID(operation.ObjectID))
		if !oldOK || !currentOK {
			return nil, fmt.Errorf("rename index target is absent")
		}
		return []string{fmt.Sprintf("ALTER INDEX %s RENAME TO %s", physical.QualifiedIdentifier(r.schema.Namespace.Name, old.Name), physical.QuoteIdentifier(current.Name))}, nil
	default:
		return nil, fmt.Errorf("operation kind %s was not lowered", operation.Kind)
	}
}

func postgresqlExtension(extensions []physical.Extension, id ir.ExtensionID) (physical.Extension, bool) {
	for _, extension := range extensions {
		if extension.ID == id {
			return extension, true
		}
	}
	return physical.Extension{}, false
}

func postgresqlOutboxDeliveryBackfill(system physical.SystemSchema) string {
	outbox := physical.OutboxSystemObjectV1().Name
	delivery := physical.OutboxDeliverySystemObjectV1().Name
	for _, object := range system.Objects {
		if physical.IsOutboxSystemObjectV1(object) {
			outbox = object.Name
		}
		if physical.IsOutboxDeliverySystemObjectV1(object) {
			delivery = object.Name
		}
	}
	columns := strings.Join([]string{physical.QuoteIdentifier("causation_id"), physical.QuoteIdentifier("status"), physical.QuoteIdentifier("first_recorded_at"), physical.QuoteIdentifier("attempt_count"), physical.QuoteIdentifier("available_at"), physical.QuoteIdentifier("updated_at")}, ",")
	return "INSERT INTO " + physical.QualifiedIdentifier(system.Namespace.Name, delivery) + " (" + columns + ") SELECT " + physical.QuoteIdentifier("causation_id") + ",'pending',MIN(" + physical.QuoteIdentifier("recorded_at") + "),0,MIN(" + physical.QuoteIdentifier("recorded_at") + "),MIN(" + physical.QuoteIdentifier("recorded_at") + ") FROM " + physical.QualifiedIdentifier(system.Namespace.Name, outbox) + " GROUP BY " + physical.QuoteIdentifier("causation_id") + " ON CONFLICT (" + physical.QuoteIdentifier("causation_id") + ") DO NOTHING"
}

func validatePostgreSQLColumnInventory(beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable, owners map[migration.OperationID]ir.ModelID, operations []migration.Operation) error {
	for tableID, before := range beforeTables {
		after, exists := afterTables[tableID]
		if !exists {
			continue
		}
		dropped, added := map[ir.FieldID]bool{}, map[ir.FieldID]bool{}
		for _, operation := range operations {
			if owners[operation.ID] != tableID {
				continue
			}
			switch operation.Kind {
			case migration.DropColumn:
				dropped[ir.FieldID(operation.ObjectID)] = true
			case migration.AddColumn:
				added[ir.FieldID(operation.ObjectID)] = true
			}
		}
		recreated := map[ir.FieldID]bool{}
		for field := range dropped {
			recreated[field] = added[field]
		}
		retained := map[ir.FieldID]bool{}
		for _, column := range after.Columns {
			retained[column.ID] = !recreated[column.ID]
		}
		actual := make([]ir.FieldID, 0, len(after.Columns))
		for _, column := range before.Columns {
			if retained[column.ID] {
				actual = append(actual, column.ID)
			}
		}
		for _, operation := range operations {
			if operation.Kind == migration.AddColumn && owners[operation.ID] == tableID {
				actual = append(actual, ir.FieldID(operation.ObjectID))
			}
		}
		expected := make([]ir.FieldID, 0, len(after.Columns))
		for _, column := range after.Columns {
			expected = append(expected, column.ID)
		}
		sort.Slice(actual, func(i, j int) bool { return actual[i] < actual[j] })
		sort.Slice(expected, func(i, j int) bool { return expected[i] < expected[j] })
		if !reflect.DeepEqual(actual, expected) {
			return fmt.Errorf("table %s final column inventory cannot be represented by ALTER TABLE", tableID)
		}
	}
	return nil
}

func (r ddlRenderer) setColumnDefault(table physical.PhysicalTable, before, after physical.PhysicalColumn) ([]string, error) {
	target := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s ", physical.QualifiedIdentifier(r.schema.Namespace.Name, table.Name), physical.QuoteIdentifier(after.Name))
	beforeIdentity := postgresqlIdentityDefault(before.Default)
	afterIdentity := postgresqlIdentityDefault(after.Default)
	if afterIdentity {
		if beforeIdentity {
			return nil, fmt.Errorf("identity default did not semantically change")
		}
		statements := make([]string, 0, 2)
		if before.Default.Kind != physical.DefaultNone {
			statements = append(statements, target+"DROP DEFAULT")
		}
		statements = append(statements, target+"ADD GENERATED BY DEFAULT AS IDENTITY")
		return statements, nil
	}
	value, err := r.defaultValue(table, after.Default)
	if err != nil {
		return nil, err
	}
	statements := make([]string, 0, 2)
	if beforeIdentity {
		statements = append(statements, target+"DROP IDENTITY")
	}
	statements = append(statements, target+"SET DEFAULT "+value)
	return statements, nil
}

func postgresqlIdentityDefault(value physical.PhysicalDefault) bool {
	return value.Kind == physical.DefaultProvider && value.Expression != nil && value.Expression.Symbol != nil && value.Expression.Symbol.Identity == "golem.postgresql.default.identity.v1"
}

func oneStatement(statement string, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	return []string{statement}, nil
}

func postgresqlOperationOwners(before, after physical.PhysicalSchema, operations []migration.Operation) (map[migration.OperationID]ir.ModelID, error) {
	owners := map[string]ir.ModelID{}
	add := func(table physical.PhysicalTable) error {
		ids := []string{string(table.ID)}
		for _, column := range table.Columns {
			ids = append(ids, string(column.ID))
		}
		if table.PrimaryKey != nil {
			ids = append(ids, string(table.PrimaryKey.ID))
		}
		for _, key := range table.Uniques {
			ids = append(ids, string(key.ID))
		}
		for _, foreign := range table.ForeignKeys {
			ids = append(ids, string(foreign.ID))
		}
		for _, check := range table.Checks {
			ids = append(ids, string(check.ID))
		}
		for _, index := range table.Indexes {
			ids = append(ids, string(index.ID))
		}
		for _, id := range ids {
			if owner, exists := owners[id]; exists && owner != table.ID {
				return fmt.Errorf("postgresql migration stable object ID %s has multiple table owners", id)
			}
			owners[id] = table.ID
		}
		return nil
	}
	for _, table := range before.Tables {
		if err := add(table); err != nil {
			return nil, err
		}
	}
	for _, table := range after.Tables {
		if err := add(table); err != nil {
			return nil, err
		}
	}
	result := map[migration.OperationID]ir.ModelID{}
	for _, operation := range operations {
		if operation.Kind == migration.RecordSchemaVersion || operation.Kind == migration.AddSystemObject || operation.Kind == migration.CreateProviderExtension || operation.Kind == migration.DropProviderExtension || operation.Kind == migration.UpgradeSemanticState {
			continue
		}
		owner, exists := owners[operation.ObjectID]
		if !exists {
			return nil, fmt.Errorf("postgresql migration object %s has no table owner", operation.ObjectID)
		}
		result[operation.ID] = owner
	}
	return result, nil
}

func postgresqlSystemObject(system physical.SystemSchema, id ir.ObjectID) (physical.SystemObject, bool) {
	for _, object := range system.Objects {
		if object.ID == id {
			return object, true
		}
	}
	return physical.SystemObject{}, false
}

func postgresqlTableMap(tables []physical.PhysicalTable) map[ir.ModelID]physical.PhysicalTable {
	result := make(map[ir.ModelID]physical.PhysicalTable, len(tables))
	for _, table := range tables {
		result[table.ID] = table
	}
	return result
}

func postgresqlColumn(table physical.PhysicalTable, id ir.FieldID) (physical.PhysicalColumn, bool) {
	for _, value := range table.Columns {
		if value.ID == id {
			return value, true
		}
	}
	return physical.PhysicalColumn{}, false
}

func referencedKeyRenames(beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable, owners map[migration.OperationID]ir.ModelID, operations []migration.Operation) map[string]bool {
	present := map[migration.OperationKind]map[string]bool{}
	for _, operation := range operations {
		if present[operation.Kind] == nil {
			present[operation.Kind] = map[string]bool{}
		}
		present[operation.Kind][operation.ObjectID] = true
	}
	result := map[string]bool{}
	for _, operation := range operations {
		add := migration.AddUnique
		switch operation.Kind {
		case migration.DropPrimaryKey:
			add = migration.AddPrimaryKey
		case migration.DropUnique:
		default:
			continue
		}
		if !present[add][operation.ObjectID] {
			continue
		}
		tableID := owners[operation.ID]
		before, hadBefore := beforeTables[tableID]
		after, hasAfter := afterTables[tableID]
		if !hadBefore || !hasAfter {
			continue
		}
		old, oldOK := postgresqlKey(before, operation.Kind, operation.ObjectID)
		current, currentOK := postgresqlKey(after, add, operation.ObjectID)
		if !oldOK || !currentOK || old.Name == current.Name {
			continue
		}
		oldIdentity, currentIdentity := old, current
		oldIdentity.Name, currentIdentity.Name = "", ""
		if !reflect.DeepEqual(oldIdentity, currentIdentity) {
			continue
		}
		if retainedForeignKeyReferencesKey(beforeTables, afterTables, tableID, old.Columns, present[migration.DropForeignKey]) {
			result[operation.ObjectID] = true
		}
	}
	return result
}

func retainedForeignKeyReferencesKey(beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable, tableID ir.ModelID, columns []ir.FieldID, dropped map[string]bool) bool {
	for childID, child := range beforeTables {
		if _, retained := afterTables[childID]; !retained {
			continue
		}
		for _, foreignKey := range child.ForeignKeys {
			if foreignKey.ReferencedTable != tableID || !reflect.DeepEqual(foreignKey.ReferencedColumns, columns) || dropped[string(foreignKey.ID)] {
				continue
			}
			if _, stillDeclared := postgresqlForeignKey(afterTables[childID], foreignKey.ID); stillDeclared {
				return true
			}
		}
	}
	return false
}

func postgresqlKey(table physical.PhysicalTable, kind migration.OperationKind, objectID string) (physical.PhysicalKey, bool) {
	if kind == migration.AddPrimaryKey || kind == migration.DropPrimaryKey {
		if table.PrimaryKey != nil && string(table.PrimaryKey.ID) == objectID {
			return *table.PrimaryKey, true
		}
		return physical.PhysicalKey{}, false
	}
	for _, value := range table.Uniques {
		if string(value.ID) == objectID {
			return value, true
		}
	}
	return physical.PhysicalKey{}, false
}

func postgresqlForeignKey(table physical.PhysicalTable, id ir.ForeignKeyID) (physical.PhysicalForeignKey, bool) {
	for _, value := range table.ForeignKeys {
		if value.ID == id {
			return value, true
		}
	}
	return physical.PhysicalForeignKey{}, false
}

func postgresqlCheck(table physical.PhysicalTable, id ir.CheckID) (physical.PhysicalCheck, bool) {
	for _, value := range table.Checks {
		if value.ID == id {
			return value, true
		}
	}
	return physical.PhysicalCheck{}, false
}

func postgresqlIndex(table physical.PhysicalTable, id ir.IndexID) (physical.PhysicalIndex, bool) {
	for _, value := range table.Indexes {
		if value.ID == id {
			return value, true
		}
	}
	return physical.PhysicalIndex{}, false
}

type postgresqlLedgerRow struct {
	migrationID, parentChainHash, chainHash             string
	beforePhysicalFingerprint, afterPhysicalFingerprint string
	fileChecksums, phases                               []byte
	appliedAt                                           time.Time
}

type postgresqlLedgerFile struct {
	Path   string           `json:"path"`
	SHA256 migration.Digest `json:"sha256"`
}

type postgresqlLedgerPhase struct {
	Ordinal          uint32                `json:"ordinal"`
	Status           migration.PhaseStatus `json:"status"`
	AfterFingerprint migration.Digest      `json:"afterFingerprint"`
}

func readPostgreSQLLedger(ctx context.Context, query catalogQueryer, system physical.SystemSchema) ([]migration.LedgerEntry, error) {
	ledgerName, err := postgresqlLedgerName(system)
	if err != nil {
		return nil, err
	}
	statement := fmt.Sprintf("SELECT migration_id,parent_chain_hash,chain_hash,file_checksums,before_physical_fingerprint,after_physical_fingerprint,phases,applied_at FROM %s ORDER BY migration_id", physical.QualifiedIdentifier(system.Namespace.Name, ledgerName))
	rows, err := query.QueryxContext(ctx, statement)
	if err != nil {
		return nil, fmt.Errorf("postgresql ledger read: %w", err)
	}
	defer rows.Close()
	var raw []postgresqlLedgerRow
	for rows.Next() {
		var row postgresqlLedgerRow
		if err := rows.Scan(&row.migrationID, &row.parentChainHash, &row.chainHash, &row.fileChecksums, &row.beforePhysicalFingerprint, &row.afterPhysicalFingerprint, &row.phases, &row.appliedAt); err != nil {
			return nil, err
		}
		raw = append(raw, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	byParent := map[migration.Digest]postgresqlLedgerRow{}
	for _, row := range raw {
		parent := migration.Digest(row.parentChainHash)
		if _, duplicate := byParent[parent]; duplicate {
			return nil, fmt.Errorf("postgresql ledger has a branch at parent hash %q", parent)
		}
		byParent[parent] = row
	}
	result := make([]migration.LedgerEntry, 0, len(raw))
	parent := migration.Digest("")
	for len(result) < len(raw) {
		row, exists := byParent[parent]
		if !exists {
			return nil, fmt.Errorf("postgresql ledger chain is disconnected")
		}
		entry, decodeErr := decodePostgreSQLLedgerRow(row)
		if decodeErr != nil {
			return nil, decodeErr
		}
		result = append(result, entry)
		delete(byParent, parent)
		parent = entry.ChainHash
	}
	return result, nil
}

func decodePostgreSQLLedgerRow(row postgresqlLedgerRow) (migration.LedgerEntry, error) {
	var files []postgresqlLedgerFile
	if err := decodePostgreSQLLedgerJSON(row.fileChecksums, &files); err != nil {
		return migration.LedgerEntry{}, fmt.Errorf("postgresql ledger migration %s file checksums: %w", row.migrationID, err)
	}
	var phases []postgresqlLedgerPhase
	if err := decodePostgreSQLLedgerJSON(row.phases, &phases); err != nil {
		return migration.LedgerEntry{}, fmt.Errorf("postgresql ledger migration %s phases: %w", row.migrationID, err)
	}
	entry := migration.LedgerEntry{MigrationID: migration.MigrationID(row.migrationID), ParentChainHash: migration.Digest(row.parentChainHash), ChainHash: migration.Digest(row.chainHash), BeforePhysical: migration.Digest(row.beforePhysicalFingerprint), AfterPhysical: migration.Digest(row.afterPhysicalFingerprint), AppliedAt: row.appliedAt.UTC()}
	for _, file := range files {
		entry.Files = append(entry.Files, migration.FileChecksum{Path: file.Path, SHA256: file.SHA256})
	}
	for _, phase := range phases {
		entry.Phases = append(entry.Phases, migration.LedgerPhase{Ordinal: phase.Ordinal, Status: phase.Status, AfterFingerprint: phase.AfterFingerprint})
	}
	return entry, nil
}

func decodePostgreSQLLedgerJSON(value []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return err
	}
	return nil
}

func encodePostgreSQLLedger(entry migration.LedgerEntry) ([]byte, []byte, error) {
	files := make([]postgresqlLedgerFile, len(entry.Files))
	for index, file := range entry.Files {
		files[index] = postgresqlLedgerFile{Path: file.Path, SHA256: file.SHA256}
	}
	phases := make([]postgresqlLedgerPhase, len(entry.Phases))
	for index, phase := range entry.Phases {
		phases[index] = postgresqlLedgerPhase{Ordinal: phase.Ordinal, Status: phase.Status, AfterFingerprint: phase.AfterFingerprint}
	}
	fileBytes, err := json.Marshal(files)
	if err != nil {
		return nil, nil, err
	}
	phaseBytes, err := json.Marshal(phases)
	if err != nil {
		return nil, nil, err
	}
	return fileBytes, phaseBytes, nil
}

func (provider *Provider) applyMigration(ctx context.Context, database *sqlx.DB, manifest migration.Manifest, files map[string][]byte) (err error) {
	if database == nil {
		return fmt.Errorf("postgresql migration: database is nil")
	}
	if err := migration.VerifyManifest(manifest, files); err != nil {
		return fmt.Errorf("postgresql migration manifest: %w", err)
	}
	if !samePostgreSQLProviderManifest(manifest.Provider, provider.Manifest()) || manifest.Provider.Provider != ir.PostgreSQL {
		return fmt.Errorf("postgresql migration manifest provider does not match the active provider")
	}
	if len(manifest.Entries) == 0 {
		return fmt.Errorf("postgresql migration has no reviewed entry")
	}
	if _, err := probeCapabilities(ctx, database); err != nil {
		return err
	}
	lockSchema, err := physical.NormalizeHistorical(manifest.Entries[0].AfterSnapshot)
	if err != nil {
		return err
	}
	migrationfailpoint.Reach(ctx, "before_first_phase")
	transaction, err := database.BeginTxx(ctx, &sql.TxOptions{})
	if err != nil {
		return fmt.Errorf("postgresql migration begin: %w", err)
	}
	defer transaction.Rollback()
	if _, err := transaction.ExecContext(ctx, `SELECT pg_catalog.pg_advisory_xact_lock($1)`, postgreslock.MigrationKey(string(lockSchema.Namespace.Name))); err != nil {
		return fmt.Errorf("postgresql migration advisory lock: %w", err)
	}
	ledgerExists, err := postgresqlLedgerExists(ctx, transaction, systemSchema())
	if err != nil {
		return err
	}
	if !ledgerExists {
		return provider.applyBootstrapEntry(ctx, transaction, manifest, files)
	}
	ledger, err := readPostgreSQLLedger(ctx, transaction, systemSchema())
	if err != nil {
		return err
	}
	if len(ledger) > len(manifest.Entries) {
		return fmt.Errorf("postgresql migration ledger is ahead of reviewed manifest")
	}
	prefix := manifest
	prefix.Entries = manifest.Entries[:len(ledger)]
	if err := migration.VerifyLedger(prefix, ledger); err != nil {
		return fmt.Errorf("postgresql migration starting ledger: %w", err)
	}
	if len(ledger) == len(manifest.Entries) {
		return fmt.Errorf("postgresql migration has no unapplied reviewed entry")
	}
	entry := manifest.Entries[len(ledger)]
	beforeReviewed, afterReviewed, err := reviewedEntrySnapshots(entry)
	if err != nil {
		return err
	}
	plan, err := provider.planIncremental(entry)
	if err != nil {
		return err
	}
	if err := verifyPostgreSQLMigrationArtifact(entry, files, plan.SQL()); err != nil {
		return err
	}
	actualBefore, err := provider.introspectReviewedQuery(ctx, transaction, beforeReviewed)
	if err != nil {
		return fmt.Errorf("postgresql migration starting introspection: %w", err)
	}
	if err := physical.CompareFingerprints(entry.BeforeSnapshot, actualBefore); err != nil {
		return fmt.Errorf("postgresql migration starting fingerprint: %w", err)
	}
	previousIncarnation, err := beforeDataIncarnation(ctx, transaction, entry)
	if err != nil {
		return err
	}

	if err := executePostgreSQLIncrementalPlan(ctx, transaction, entry, files, plan); err != nil {
		return err
	}
	if err := applyDataIncarnation(ctx, transaction, entry, previousIncarnation); err != nil {
		return err
	}

	actualAfter, err := provider.introspectReviewedQuery(ctx, transaction, afterReviewed)
	if err != nil {
		return fmt.Errorf("postgresql migration final introspection: %w", err)
	}
	if err := physical.CompareFingerprints(entry.AfterSnapshot, actualAfter); err != nil {
		return fmt.Errorf("postgresql migration final fingerprint: %w", err)
	}
	migrationfailpoint.Reach(ctx, "inside_transaction_before_ledger")
	if err := writePostgreSQLLedger(ctx, transaction, manifest, len(ledger), entry); err != nil {
		return err
	}
	migrationfailpoint.Reach(ctx, "inside_transaction_before_commit")
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("postgresql migration commit: %w", err)
	}
	migrationfailpoint.Reach(ctx, "after_phase_commit")
	return nil
}

func executePostgreSQLIncrementalPlan(ctx context.Context, transaction *sqlx.Tx, entry migration.ManifestEntry, files map[string][]byte, plan IncrementalPlan) error {
	statements := 0
	for _, step := range plan.steps {
		switch {
		case step.correction != "":
			if err := executePostgreSQLCorrection(ctx, transaction, entry, files); err != nil {
				return err
			}
		case step.backfill != "":
			if err := executeReviewedPostgreSQLBackfill(ctx, transaction, entry, files, step.backfill); err != nil {
				return err
			}
		case step.postcondition != nil:
			if err := verifyPostgreSQLGeneratedPostcondition(ctx, transaction, entry, *step.postcondition); err != nil {
				return err
			}
		default:
			if _, err := transaction.ExecContext(ctx, step.statement); err != nil {
				return fmt.Errorf("postgresql migration statement %d: %w", statements, err)
			}
			statements++
		}
	}
	return nil
}

func executeReviewedPostgreSQLBackfill(ctx context.Context, transaction *sqlx.Tx, entry migration.ManifestEntry, files map[string][]byte, operationID migration.OperationID) error {
	var companion *migration.ManualCompanion
	for index := range entry.Manual {
		if entry.Manual[index].OperationID == operationID {
			companion = &entry.Manual[index]
			break
		}
	}
	if companion == nil {
		return fmt.Errorf("postgresql migration %s reviewed backfill %s has no companion", entry.ID, operationID)
	}
	content, exists := files[companion.File.Path]
	if !exists || migration.Checksum(content) != companion.File.SHA256 {
		return fmt.Errorf("postgresql migration %s reviewed backfill %s artifact is missing or rewritten", entry.ID, operationID)
	}
	if err := migration.ValidateReviewedBackfillArtifact(content); err != nil {
		return fmt.Errorf("postgresql migration %s reviewed backfill %s artifact: %w", entry.ID, operationID, err)
	}
	if err := executeAtomicPostgreSQLReviewedSQL(ctx, transaction, content); err != nil {
		return fmt.Errorf("postgresql migration %s reviewed backfill %s: %w", entry.ID, operationID, err)
	}
	return nil
}

// Preparation proves the existing single-statement contract without executing
// author SQL at the protocol level, where even a single COMMIT can escape Tx.
// The constant PL/pgSQL wrapper executes it through atomic SPI instead. The
// migration's outer transaction remains the sole commit/rollback owner.
func executeAtomicPostgreSQLReviewedSQL(ctx context.Context, transaction *sqlx.Tx, content []byte) error {
	prepared, err := transaction.PrepareContext(ctx, string(content))
	if err != nil {
		return fmt.Errorf("not exactly one preparable statement")
	}
	if err := prepared.Close(); err != nil {
		return fmt.Errorf("reviewed SQL preparation cleanup failed")
	}
	var languageAvailable bool
	if err := transaction.QueryRowxContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_language WHERE lanname='plpgsql' AND lanpltrusted AND pg_catalog.has_language_privilege(oid,'USAGE'))`).Scan(&languageAvailable); err != nil {
		return fmt.Errorf("reviewed SQL atomic language capability could not be checked")
	}
	if !languageAvailable {
		return fmt.Errorf("reviewed SQL atomic execution requires installed trusted PL/pgSQL with USAGE")
	}
	// The SQL stays parameter data; it is never interpolated into the wrapper.
	// A transaction-local setting disappears on outer commit or rollback. Clear
	// it before author SQL runs, retaining the bounded text only in the local.
	if _, err := transaction.ExecContext(ctx, `SELECT pg_catalog.set_config('golem.reviewed_sql',$1,true) IS NOT NULL`, string(content)); err != nil {
		return fmt.Errorf("reviewed SQL atomic execution could not be prepared")
	}
	const atomicExecution = `DO LANGUAGE plpgsql $golem_reviewed_sql$
DECLARE
    golem_reviewed_command pg_catalog.text;
BEGIN
    golem_reviewed_command := pg_catalog.current_setting('golem.reviewed_sql');
    PERFORM pg_catalog.set_config('golem.reviewed_sql','',true);
    EXECUTE golem_reviewed_command;
END;
$golem_reviewed_sql$`
	if _, err := transaction.ExecContext(ctx, atomicExecution); err != nil {
		return fmt.Errorf("reviewed SQL failed in the atomic migration context")
	}
	return nil
}

func verifyPostgreSQLGeneratedPostcondition(ctx context.Context, transaction *sqlx.Tx, entry migration.ManifestEntry, condition generatedPostcondition) error {
	predicate, err := condition.predicate()
	if err != nil {
		return fmt.Errorf("postgresql migration %s postcondition %s has unknown generated invariant kind", entry.ID, condition.operation)
	}
	statement := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s", physical.QualifiedIdentifier(condition.namespace, condition.table), predicate)
	var remaining int64
	if err := transaction.QueryRowxContext(ctx, statement).Scan(&remaining); err != nil {
		return fmt.Errorf("postgresql migration %s postcondition %s could not be evaluated", entry.ID, condition.operation)
	}
	if remaining != 0 {
		return fmt.Errorf("postgresql migration %s postcondition %s failed: %d rows violate the generated invariant", entry.ID, condition.operation, remaining)
	}
	return nil
}

func samePostgreSQLProviderManifest(left, right physical.ProviderManifest) bool {
	a, b := left, right
	a.Capabilities = append([]physical.CapabilityFact(nil), left.Capabilities...)
	b.Capabilities = append([]physical.CapabilityFact(nil), right.Capabilities...)
	less := func(values []physical.CapabilityFact) func(int, int) bool {
		return func(i, j int) bool {
			if values[i].ID != values[j].ID {
				return values[i].ID < values[j].ID
			}
			if values[i].Version != values[j].Version {
				return values[i].Version < values[j].Version
			}
			return values[i].Verification < values[j].Verification
		}
	}
	sort.Slice(a.Capabilities, less(a.Capabilities))
	sort.Slice(b.Capabilities, less(b.Capabilities))
	return reflect.DeepEqual(a, b)
}

func (provider *Provider) applyBootstrapEntry(ctx context.Context, transaction *sqlx.Tx, manifest migration.Manifest, files map[string][]byte) error {
	entry := manifest.Entries[0]
	semantic, err := migration.DiffReviewed(entry.BeforeSnapshot, entry.AfterSnapshot)
	if err != nil {
		return fmt.Errorf("postgresql initial migration %s semantic diff: %w", entry.ID, err)
	}
	if !semantic.Initial || semantic.Provider != ir.PostgreSQL || !reflect.DeepEqual(semantic.Operations, entry.Operations) || !reflect.DeepEqual(semantic.Phases, entry.Phases) {
		return fmt.Errorf("postgresql initial migration %s lacks the exact reviewed bootstrap plan", entry.ID)
	}
	if err := migration.ValidatePlan(semantic, entry.Approvals); err != nil {
		return fmt.Errorf("postgresql initial migration %s invalid reviewed plan: %w", entry.ID, err)
	}
	if len(entry.Manual) != 0 {
		return fmt.Errorf("postgresql initial migration %s uses unsupported manual semantics", entry.ID)
	}
	for _, operation := range semantic.Operations {
		if operation.Mode != migration.Transactional || operation.Transform != nil || operation.Kind == migration.ManualStep || operation.Kind == migration.BackfillColumn || operation.Kind == migration.RebuildTable || operation.Kind == migration.ValidateConstraint || operation.Kind == migration.AlterColumnType {
			return fmt.Errorf("postgresql initial migration %s operation %s is outside the automatic transactional baseline", entry.ID, operation.ID)
		}
	}
	after, err := physical.NormalizeHistorical(entry.AfterSnapshot)
	if err != nil {
		return err
	}
	reviewed, err := reviewedInitial(entry)
	if err != nil {
		return err
	}
	script, err := provider.renderReviewedInitialSnapshot(reviewed)
	if err != nil {
		return err
	}
	if err := verifyPostgreSQLMigrationArtifact(entry, files, script.SQL()); err != nil {
		return err
	}
	if err := requireBlankNamespace(ctx, transaction, after.Namespace.Name, nil); err != nil {
		return err
	}
	if err := requireBlankNamespace(ctx, transaction, after.System.Namespace.Name, nil); err != nil {
		return err
	}
	beforeReviewed, afterReviewed, err := reviewedEntrySnapshots(entry)
	if err != nil {
		return err
	}
	actualBefore, err := provider.introspectReviewedQuery(ctx, transaction, beforeReviewed)
	if err != nil {
		return fmt.Errorf("postgresql initial migration starting introspection: %w", err)
	}
	if err := physical.CompareFingerprints(entry.BeforeSnapshot, actualBefore); err != nil {
		return fmt.Errorf("postgresql initial migration starting fingerprint: %w", err)
	}
	previousIncarnation, err := beforeDataIncarnation(ctx, transaction, entry)
	if err != nil {
		return err
	}

	for index, statement := range script.statements {
		if _, err := transaction.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("postgresql initial migration statement %d: %w", index, err)
		}
	}
	if err := applyDataIncarnation(ctx, transaction, entry, previousIncarnation); err != nil {
		return err
	}

	actualAfter, err := provider.introspectReviewedQuery(ctx, transaction, afterReviewed)
	if err != nil {
		return fmt.Errorf("postgresql initial migration final introspection: %w", err)
	}
	if err := physical.CompareFingerprints(entry.AfterSnapshot, actualAfter); err != nil {
		return fmt.Errorf("postgresql initial migration final fingerprint: %w", err)
	}
	migrationfailpoint.Reach(ctx, "inside_transaction_before_ledger")
	if err := writePostgreSQLLedger(ctx, transaction, manifest, 0, entry); err != nil {
		return err
	}
	migrationfailpoint.Reach(ctx, "inside_transaction_before_commit")
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("postgresql initial migration commit: %w", err)
	}
	migrationfailpoint.Reach(ctx, "after_phase_commit")
	return nil
}

func verifyPostgreSQLMigrationArtifact(entry migration.ManifestEntry, files map[string][]byte, expectedSQL string) error {
	var sqlFile *migration.FileChecksum
	for index := range entry.Files {
		if !strings.HasSuffix(entry.Files[index].Path, ".sql") {
			continue
		}
		if sqlFile != nil {
			return fmt.Errorf("postgresql migration %s binds multiple SQL artifacts", entry.ID)
		}
		sqlFile = &entry.Files[index]
	}
	if sqlFile == nil {
		return fmt.Errorf("postgresql migration %s has no manifest-bound SQL artifact", entry.ID)
	}
	content, exists := files[sqlFile.Path]
	if !exists || !bytes.Equal(content, []byte(expectedSQL)) {
		return fmt.Errorf("postgresql migration %s SQL artifact differs from deterministic typed rendering", entry.ID)
	}
	return nil
}

func postgresqlLedgerExists(ctx context.Context, query rowQueryer, system physical.SystemSchema) (bool, error) {
	name, err := postgresqlLedgerName(system)
	if err != nil {
		return false, err
	}
	var count int
	if err := query.QueryRowxContext(ctx, `SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname=$2 AND c.relkind='r'`, string(system.Namespace.Name), string(name)).Scan(&count); err != nil {
		return false, fmt.Errorf("postgresql migration inspect ledger: %w", err)
	}
	return count == 1, nil
}

func postgresqlLedgerName(system physical.SystemSchema) (physical.PhysicalName, error) {
	for _, object := range system.Objects {
		if object.Kind == physical.SystemMigrationLedger && object.Version == 1 {
			return object.Name, nil
		}
	}
	return "", fmt.Errorf("postgresql migration ledger v1 is absent from the system schema")
}

func writePostgreSQLLedger(ctx context.Context, transaction *sqlx.Tx, manifest migration.Manifest, applied int, entry migration.ManifestEntry) error {
	record := migration.LedgerEntry{MigrationID: entry.ID, ParentChainHash: entry.ParentChainHash, ChainHash: entry.ChainHash, Files: append([]migration.FileChecksum(nil), entry.Files...), BeforePhysical: entry.BeforePhysical, AfterPhysical: entry.AfterPhysical, AppliedAt: time.Now().UTC().Truncate(time.Microsecond)}
	for _, phase := range entry.Phases {
		record.Phases = append(record.Phases, migration.LedgerPhase{Ordinal: phase.Ordinal, Status: migration.PhaseApplied, AfterFingerprint: phase.AfterFingerprint})
	}
	files, phases, err := encodePostgreSQLLedger(record)
	if err != nil {
		return fmt.Errorf("postgresql migration ledger encoding: %w", err)
	}
	ledgerName, err := postgresqlLedgerName(entry.AfterSnapshot.System)
	if err != nil {
		return err
	}
	statement := fmt.Sprintf("INSERT INTO %s (migration_id,parent_chain_hash,chain_hash,file_checksums,before_physical_fingerprint,after_physical_fingerprint,phases,applied_at) VALUES ($1,$2,$3,$4::jsonb,$5,$6,$7::jsonb,$8)", physical.QualifiedIdentifier(entry.AfterSnapshot.System.Namespace.Name, ledgerName))
	if _, err := transaction.ExecContext(ctx, statement, string(record.MigrationID), string(record.ParentChainHash), string(record.ChainHash), files, string(record.BeforePhysical), string(record.AfterPhysical), phases, record.AppliedAt); err != nil {
		return fmt.Errorf("postgresql migration ledger write: %w", err)
	}
	finalLedger, err := readPostgreSQLLedger(ctx, transaction, entry.AfterSnapshot.System)
	if err != nil {
		return err
	}
	finalManifest := manifest
	finalManifest.Entries = manifest.Entries[:applied+1]
	if err := migration.VerifyLedger(finalManifest, finalLedger); err != nil {
		return fmt.Errorf("postgresql migration final ledger: %w", err)
	}
	return nil
}
