package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	"github.com/jmoiron/sqlx"
)

// ColumnCopy is one explicit, identity-preserving leg of a SQLite rebuild.
// Generated and newly defaulted columns are intentionally absent.
type ColumnCopy struct {
	FieldID               ir.FieldID
	Source                physical.PhysicalName
	Destination           physical.PhysicalName
	InitializeConcurrency bool
}

// TableRebuild is the reviewed semantic description lowered to SQLite's
// complete-table replacement algorithm. SQL remains provider-private.
type TableRebuild struct {
	TableID         ir.ModelID
	SourceTableName physical.PhysicalName
	TemporaryName   physical.PhysicalName
	DesiredTable    physical.PhysicalTable
	OperationIDs    []migration.OperationID
	Columns         []ColumnCopy
}

// IncrementalPlan is an immutable provider-generated execution plan. Rebuilds
// are exposed for auditability; executable statements cannot be supplied by a
// caller.
type IncrementalPlan struct {
	MigrationID migration.MigrationID
	Rebuilds    []TableRebuild
	steps       []migrationStep
	guards      []structuralGuard
}

type migrationStep struct {
	statements []string
	rebuild    *TableRebuild
	backfill   *sqliteReviewedBackfill
	validate   *sqliteReviewedBackfill
	correction *sqliteDataCorrection
}

type structuralGuard struct {
	tableID ir.ModelID
	action  string
}

// PlanIncremental lowers an already reviewed semantic migration entry. It
// accepts closed required-column backfills and data corrections; it never
// invents casts or accepts arbitrary schema/data transforms.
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
// reviewed entry. A call never skips, rewrites, or batches ledger entries.
func (provider *Provider) ApplyMigration(ctx context.Context, database *sqlx.DB, manifest migration.Manifest, files map[string][]byte) error {
	return provider.applyMigration(ctx, database, manifest, files)
}

// RenderMigration returns the exact provider DDL reviewed for one typed entry.
// ApplyMigration independently reconstructs the same private plan from the
// checksummed snapshots; reviewed SQL is never accepted as executable input.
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
	var statements []string
	for _, step := range plan.steps {
		switch {
		case step.correction != nil:
			statements = append(statements, "-- golem reviewed data correction companion "+string(step.correction.operation), "-- golem generated data correction postcondition "+string(step.correction.companion.Postcondition))
		case step.backfill != nil:
			statements = append(statements, "-- golem reviewed backfill companion "+string(step.backfill.operation))
		case step.validate != nil:
			statements = append(statements, "-- golem generated postcondition "+string(step.validate.validation))
		default:
			statements = append(statements, step.statements...)
		}
	}
	return Script{statements: statements}, nil
}

func (provider *Provider) verifyReviewedSQL(manifest migration.Manifest, files map[string][]byte) error {
	for _, entry := range manifest.Entries {
		var sqlPath string
		for _, file := range entry.Files {
			if strings.HasSuffix(file.Path, ".sql") {
				if sqlPath != "" {
					return fmt.Errorf("sqlite migration %s has multiple reviewed SQL artifacts", entry.ID)
				}
				sqlPath = file.Path
			}
		}
		if sqlPath == "" {
			return fmt.Errorf("sqlite migration %s has no reviewed SQL artifact", entry.ID)
		}
		script, err := provider.RenderMigration(entry)
		if err != nil {
			return fmt.Errorf("sqlite migration %s render reviewed SQL: %w", entry.ID, err)
		}
		if !bytes.Equal(files[sqlPath], []byte(script.SQL())) {
			return fmt.Errorf("sqlite migration %s reviewed SQL differs from deterministic provider rendering", entry.ID)
		}
	}
	return nil
}

// ReadLedger returns the exact ordered SQLite migration chain.
func (*Provider) ReadLedger(ctx context.Context, database *sqlx.DB) ([]migration.LedgerEntry, error) {
	return new(Provider).ReadLedgerForSchema(ctx, database, physical.SystemSchema{Objects: []physical.SystemObject{{Kind: physical.SystemMigrationLedger, Version: 1, Name: "_golem_migrations"}}})
}

// ReadLedgerForSchema reads the ledger object named by the selected generated
// physical schema instead of assuming a hard-coded system object identity.
func (*Provider) ReadLedgerForSchema(ctx context.Context, database *sqlx.DB, system physical.SystemSchema) ([]migration.LedgerEntry, error) {
	if database == nil {
		return nil, fmt.Errorf("sqlite ledger: database is nil")
	}
	name, err := sqliteLedgerName(system)
	if err != nil {
		return nil, err
	}
	exists, err := sqliteObjectExists(ctx, database, "table", string(name))
	if err != nil {
		return nil, err
	}
	if !exists {
		return []migration.LedgerEntry{}, nil
	}
	return readLedgerNamed(ctx, database, name)
}

func sqliteLedgerName(system physical.SystemSchema) (physical.PhysicalName, error) {
	for _, object := range system.Objects {
		if object.Kind == physical.SystemMigrationLedger && object.Version == 1 {
			return object.Name, nil
		}
	}
	return "", fmt.Errorf("sqlite migration ledger v1 is absent from the system schema")
}

func (provider *Provider) planIncremental(entry migration.ManifestEntry) (IncrementalPlan, error) {
	semantic, err := migration.ReviewedEntryPlan(entry)
	if err != nil {
		return IncrementalPlan{}, err
	}
	if semantic.Provider != ir.SQLite {
		return IncrementalPlan{}, fmt.Errorf("sqlite migration requires SQLite plan")
	}
	if err := migration.ValidatePlan(semantic, entry.Approvals); err != nil {
		return IncrementalPlan{}, fmt.Errorf("sqlite migration %s invalid reviewed plan: %w", entry.ID, err)
	}
	if migration.IsDataCorrection(entry) {
		return planSQLiteDataCorrection(entry)
	}
	backfill, err := planSQLiteReviewedBackfill(entry)
	if err != nil {
		return IncrementalPlan{}, err
	}
	for _, phase := range entry.Phases {
		if phase.Mode != migration.Transactional {
			return IncrementalPlan{}, fmt.Errorf("sqlite migration %s phase %d is not transactional", entry.ID, phase.Ordinal)
		}
	}
	for _, operation := range semantic.Operations {
		if operation.Transform != nil || operation.Kind == migration.ManualStep || operation.Kind == migration.ValidateConstraint && !sqliteConcurrencyOperation(entry.AfterSnapshot, operation) && (backfill == nil || operation.ID != backfill.validation) || operation.Kind == migration.InitializeConcurrencyColumn && !sqliteConcurrencyOperation(entry.AfterSnapshot, operation) {
			return IncrementalPlan{}, fmt.Errorf("sqlite migration %s operation %s requires an unsupported transform or manual step", entry.ID, operation.ID)
		}
	}

	beforeTables := tableMap(entry.BeforeSnapshot.Tables)
	afterTables := tableMap(entry.AfterSnapshot.Tables)
	owners, err := operationOwners(entry.BeforeSnapshot, entry.AfterSnapshot)
	if err != nil {
		return IncrementalPlan{}, err
	}
	newTables := map[ir.ModelID]bool{}
	for id := range afterTables {
		_, existed := beforeTables[id]
		newTables[id] = !existed
	}
	rebuildTables := map[ir.ModelID]bool{}
	for _, operation := range semantic.Operations {
		if operation.Kind == migration.RecordSchemaVersion {
			continue
		}
		if operation.Kind == migration.AddSystemObject {
			continue
		}
		if operation.Kind == migration.CreateProviderExtension || operation.Kind == migration.DropProviderExtension || operation.Kind == migration.UpgradeSemanticState {
			continue
		}
		tableID, ok := owners[operation.ID]
		if !ok {
			return IncrementalPlan{}, fmt.Errorf("sqlite migration %s cannot resolve owner of operation %s", entry.ID, operation.ID)
		}
		if newTables[tableID] || operation.Kind == migration.CreateTable || operation.Kind == migration.DropTable {
			continue
		}
		if !directSQLiteOperation(operation, beforeTables[tableID], afterTables[tableID]) {
			rebuildTables[tableID] = true
		}
	}
	for tableID := range reorderedTables(beforeTables, afterTables) {
		rebuildTables[tableID] = true
	}
	for tableID := range referencingTablesOfRespelledRebuilds(beforeTables, afterTables, rebuildTables, newTables) {
		rebuildTables[tableID] = true
	}

	plan := IncrementalPlan{MigrationID: entry.ID}
	if physical.HasRowVersion(entry.AfterSnapshot) && !physical.HasRowVersion(entry.BeforeSnapshot) {
		plan.steps = append(plan.steps, migrationStep{statements: renderRowVersionCounter()})
	}
	guarded := map[ir.ModelID]bool{}
	for _, operation := range semantic.Operations {
		if operation.Kind != migration.DropTable && operation.Kind != migration.RenameTable && operation.Kind != migration.RenameColumn {
			continue
		}
		tableID := owners[operation.ID]
		if !rebuildTables[tableID] && !guarded[tableID] {
			plan.guards = append(plan.guards, structuralGuard{tableID: tableID, action: string(operation.Kind)})
			guarded[tableID] = true
		}
	}
	rebuildByTable := map[ir.ModelID]TableRebuild{}
	for tableID := range rebuildTables {
		before, beforeOK := beforeTables[tableID]
		after, afterOK := afterTables[tableID]
		if !beforeOK || !afterOK {
			return IncrementalPlan{}, fmt.Errorf("sqlite migration %s cannot rebuild missing table %s", entry.ID, tableID)
		}
		// The companion fills this provider-staged column on the original
		// table before its final rebuild. Include that exact new field in the
		// stable-ID copy mapping instead of inventing a default expression.
		if backfill != nil && backfill.model == tableID {
			before.Columns = append(append([]physical.PhysicalColumn(nil), before.Columns...), backfill.column)
		}
		rebuild, buildErr := buildTableRebuild(before, after, entry.AfterPhysical)
		if buildErr != nil {
			return IncrementalPlan{}, fmt.Errorf("sqlite migration %s: %w", entry.ID, buildErr)
		}
		rebuildByTable[tableID] = rebuild
	}
	for _, operation := range semantic.Operations {
		if tableID, exists := owners[operation.ID]; exists && rebuildTables[tableID] {
			rebuild := rebuildByTable[tableID]
			rebuild.OperationIDs = append(rebuild.OperationIDs, operation.ID)
			rebuildByTable[tableID] = rebuild
		}
	}
	for _, rebuild := range rebuildByTable {
		plan.Rebuilds = append(plan.Rebuilds, rebuild)
	}
	sort.Slice(plan.Rebuilds, func(i, j int) bool { return plan.Rebuilds[i].TableID < plan.Rebuilds[j].TableID })
	refreshFullTextOwners := make(map[ir.ModelID]bool)
	for tableID := range rebuildTables {
		if len(fullTextExtensions(entry.BeforeSnapshot, tableID))+len(fullTextExtensions(entry.AfterSnapshot, tableID)) != 0 {
			refreshFullTextOwners[tableID] = true
		}
	}
	projectionOwners, err := changedFullTextProjectionOwners(entry.BeforeSnapshot, entry.AfterSnapshot, beforeTables, afterTables)
	if err != nil {
		return IncrementalPlan{}, err
	}
	for owner := range projectionOwners {
		refreshFullTextOwners[owner] = true
	}
	refreshFullText := make(map[ir.ExtensionID]bool)
	preRefresh := make([]string, 0)
	for _, owner := range sortedModelIDs(refreshFullTextOwners) {
		for _, extension := range fullTextExtensions(entry.BeforeSnapshot, owner) {
			refreshFullText[extension.ID] = true
			statements, dropErr := dropFullTextExtension(extension)
			if dropErr != nil {
				return IncrementalPlan{}, dropErr
			}
			preRefresh = append(preRefresh, statements...)
		}
		for _, extension := range fullTextExtensions(entry.AfterSnapshot, owner) {
			refreshFullText[extension.ID] = true
		}
	}
	if len(preRefresh) != 0 {
		plan.steps = append(plan.steps, migrationStep{statements: preRefresh})
	}
	if backfill != nil {
		staging, stageErr := backfill.stagingStatement()
		if stageErr != nil {
			return IncrementalPlan{}, stageErr
		}
		plan.steps = append(plan.steps, migrationStep{statements: []string{staging}}, migrationStep{backfill: backfill}, migrationStep{validate: backfill})
	}

	emitted := map[ir.ModelID]bool{}
	for _, operation := range semantic.Operations {
		if operation.Kind == migration.RecordSchemaVersion {
			continue
		}
		if operation.Kind == migration.AddSystemObject {
			object, exists := findSystemObject(entry.AfterSnapshot.System, ir.ObjectID(operation.ObjectID))
			if !exists || !sqliteRegisteredAdditiveSystemObject(object) {
				return IncrementalPlan{}, fmt.Errorf("sqlite migration %s system object %s is not registered", entry.ID, operation.ObjectID)
			}
			statement, renderErr := renderSystemObject(object)
			if renderErr != nil {
				return IncrementalPlan{}, renderErr
			}
			indexes, renderErr := renderSystemIndexes(object)
			if renderErr != nil {
				return IncrementalPlan{}, renderErr
			}
			statements := append([]string{statement}, indexes...)
			if physical.IsOutboxDeliverySystemObjectV1(object) {
				statements = append(statements, sqliteOutboxDeliveryBackfill(entry.AfterSnapshot.System))
			}
			plan.steps = append(plan.steps, migrationStep{statements: statements})
			continue
		}
		if operation.Kind == migration.CreateProviderExtension {
			extension, exists := findPhysicalExtension(entry.AfterSnapshot.Extensions, ir.ExtensionID(operation.ObjectID))
			if !exists {
				return IncrementalPlan{}, fmt.Errorf("sqlite migration %s semantic extension %s is absent", entry.ID, operation.ObjectID)
			}
			if refreshFullText[extension.ID] {
				continue
			}
			var statements []string
			var renderErr error
			if extension.Kind == fulltextcontract.IndexKind {
				owner, ownerExists := afterTables[extension.Owner.ModelID]
				if !ownerExists {
					return IncrementalPlan{}, fmt.Errorf("sqlite migration %s full-text owner is absent", entry.ID)
				}
				statements, renderErr = renderFullTextExtension(extension, owner)
				if renderErr == nil {
					var backfill []string
					backfill, renderErr = renderFullTextBackfill(extension, owner)
					statements = append(statements, backfill...)
				}
			} else {
				statements, renderErr = renderSemanticExtension(extension, false)
			}
			if renderErr != nil {
				return IncrementalPlan{}, renderErr
			}
			plan.steps = append(plan.steps, migrationStep{statements: statements})
			continue
		}
		if operation.Kind == migration.DropProviderExtension {
			extension, exists := findPhysicalExtension(entry.BeforeSnapshot.Extensions, ir.ExtensionID(operation.ObjectID))
			if !exists {
				return IncrementalPlan{}, fmt.Errorf("sqlite migration %s semantic extension %s is absent", entry.ID, operation.ObjectID)
			}
			if refreshFullText[extension.ID] {
				continue
			}
			if extension.Kind == fulltextcontract.IndexKind {
				statements, dropErr := dropFullTextExtension(extension)
				if dropErr != nil {
					return IncrementalPlan{}, dropErr
				}
				plan.steps = append(plan.steps, migrationStep{statements: statements})
				continue
			}
			descriptor, decodeErr := semanticstorage.Decode(extension)
			if decodeErr != nil {
				return IncrementalPlan{}, decodeErr
			}
			plan.steps = append(plan.steps, migrationStep{statements: []string{
				"DROP TABLE " + physical.QuoteIdentifier(physical.PhysicalName(string(descriptor.Storage)+"_vec")),
				"DROP TABLE " + physical.QuoteIdentifier(physical.PhysicalName(string(descriptor.Storage)+"_state")),
			}})
			continue
		}
		if operation.Kind == migration.UpgradeSemanticState {
			before, hadBefore := findPhysicalExtension(entry.BeforeSnapshot.Extensions, ir.ExtensionID(operation.ObjectID))
			after, hasAfter := findPhysicalExtension(entry.AfterSnapshot.Extensions, ir.ExtensionID(operation.ObjectID))
			if !hadBefore || !hasAfter {
				return IncrementalPlan{}, fmt.Errorf("sqlite migration %s semantic extension %s is absent", entry.ID, operation.ObjectID)
			}
			statements, renderErr := renderSemanticStateUpgrade(before, after)
			if renderErr != nil {
				return IncrementalPlan{}, renderErr
			}
			plan.steps = append(plan.steps, migrationStep{statements: statements})
			continue
		}
		tableID := owners[operation.ID]
		if emitted[tableID] && (newTables[tableID] || rebuildTables[tableID]) {
			continue
		}
		if newTables[tableID] {
			table := afterTables[tableID]
			statements, renderErr := renderCompleteTable(table, afterTables)
			if renderErr != nil {
				return IncrementalPlan{}, renderErr
			}
			plan.steps = append(plan.steps, migrationStep{statements: statements})
			emitted[tableID] = true
			continue
		}
		if rebuildTables[tableID] {
			rebuild := rebuildByTable[tableID]
			statements, renderErr := renderRebuild(beforeTables[tableID], afterTables[tableID], afterTables, rebuild)
			if renderErr != nil {
				return IncrementalPlan{}, renderErr
			}
			plan.steps = append(plan.steps, migrationStep{statements: statements, rebuild: &rebuild})
			emitted[tableID] = true
			continue
		}
		statements, renderErr := renderDirectOperation(operation, beforeTables, afterTables, tableID)
		if renderErr != nil {
			return IncrementalPlan{}, fmt.Errorf("sqlite migration %s operation %s: %w", entry.ID, operation.ID, renderErr)
		}
		plan.steps = append(plan.steps, migrationStep{statements: statements})
	}
	for _, tableID := range sortedModelIDs(rebuildTables) {
		if emitted[tableID] {
			continue
		}
		rebuild := rebuildByTable[tableID]
		statements, renderErr := renderRebuild(beforeTables[tableID], afterTables[tableID], afterTables, rebuild)
		if renderErr != nil {
			return IncrementalPlan{}, renderErr
		}
		plan.steps = append(plan.steps, migrationStep{statements: statements, rebuild: &rebuild})
		emitted[tableID] = true
	}
	postRefresh := make([]string, 0)
	for _, owner := range sortedModelIDs(refreshFullTextOwners) {
		for _, extension := range fullTextExtensions(entry.AfterSnapshot, owner) {
			statements, renderErr := renderFullTextExtension(extension, afterTables[owner])
			if renderErr != nil {
				return IncrementalPlan{}, renderErr
			}
			backfill, backfillErr := renderFullTextBackfill(extension, afterTables[owner])
			if backfillErr != nil {
				return IncrementalPlan{}, backfillErr
			}
			postRefresh = append(postRefresh, statements...)
			postRefresh = append(postRefresh, backfill...)
		}
	}
	if len(postRefresh) != 0 {
		plan.steps = append(plan.steps, migrationStep{statements: postRefresh})
	}
	return plan, nil
}

func changedFullTextProjectionOwners(before, after physical.PhysicalSchema, beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable) (map[ir.ModelID]bool, error) {
	result := make(map[ir.ModelID]bool)
	afterExtensions := make(map[ir.ExtensionID]physical.Extension)
	for _, extension := range after.Extensions {
		if extension.Kind == fulltextcontract.IndexKind {
			afterExtensions[extension.ID] = extension
		}
	}
	for _, previous := range before.Extensions {
		current, exists := afterExtensions[previous.ID]
		if previous.Kind != fulltextcontract.IndexKind || !exists || current.Kind != fulltextcontract.IndexKind || previous.Owner.ModelID != current.Owner.ModelID {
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

func sortedModelIDs(values map[ir.ModelID]bool) []ir.ModelID {
	result := make([]ir.ModelID, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func reorderedTables(beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable) map[ir.ModelID]bool {
	result := map[ir.ModelID]bool{}
	for tableID, before := range beforeTables {
		after, retained := afterTables[tableID]
		if !retained {
			continue
		}
		if !reflect.DeepEqual(sharedColumnOrder(before, after), sharedColumnOrder(after, before)) {
			result[tableID] = true
		}
	}
	return result
}

func sharedColumnOrder(table, other physical.PhysicalTable) []ir.FieldID {
	columns := append([]physical.PhysicalColumn(nil), table.Columns...)
	sort.SliceStable(columns, func(i, j int) bool { return columns[i].Ordinal < columns[j].Ordinal })
	result := []ir.FieldID{}
	for _, column := range columns {
		if _, shared := findColumnByID(other, column.ID); shared {
			result = append(result, column.ID)
		}
	}
	return result
}

func referencingTablesOfRespelledRebuilds(beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable, rebuilt, created map[ir.ModelID]bool) map[ir.ModelID]bool {
	result := map[ir.ModelID]bool{}
	for tableID, table := range afterTables {
		if _, retained := beforeTables[tableID]; !retained || created[tableID] || rebuilt[tableID] {
			continue
		}
		for _, foreignKey := range table.ForeignKeys {
			if !rebuilt[foreignKey.ReferencedTable] {
				continue
			}
			before, beforeOK := foreignKeyTargetSpelling(beforeTables[foreignKey.ReferencedTable], foreignKey.ReferencedColumns)
			after, afterOK := foreignKeyTargetSpelling(afterTables[foreignKey.ReferencedTable], foreignKey.ReferencedColumns)
			if !beforeOK || !afterOK || !reflect.DeepEqual(before, after) {
				result[tableID] = true
			}
		}
	}
	return result
}

func foreignKeyTargetSpelling(table physical.PhysicalTable, columns []ir.FieldID) ([]physical.PhysicalName, bool) {
	spelling := []physical.PhysicalName{table.Name}
	for _, field := range columns {
		column, exists := findColumnByID(table, field)
		if !exists {
			return nil, false
		}
		spelling = append(spelling, column.Name)
	}
	return spelling, true
}

func fullTextExtensions(schema physical.PhysicalSchema, owner ir.ModelID) []physical.Extension {
	result := make([]physical.Extension, 0)
	for _, extension := range schema.Extensions {
		if extension.Kind == fulltextcontract.IndexKind && extension.Owner.ModelID == owner {
			result = append(result, extension)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func findPhysicalExtension(extensions []physical.Extension, id ir.ExtensionID) (physical.Extension, bool) {
	for _, extension := range extensions {
		if extension.ID == id {
			return extension, true
		}
	}
	return physical.Extension{}, false
}

func directSQLiteOperation(operation migration.Operation, before, after physical.PhysicalTable) bool {
	switch operation.Kind {
	case migration.RenameTable, migration.RenameColumn, migration.CreateIndex, migration.DropIndex, migration.RenameIndex:
		return true
	case migration.AddColumn:
		for _, column := range after.Columns {
			if string(column.ID) != operation.ObjectID {
				continue
			}
			if column.Generated != nil || column.Collation != nil || column.Default.Kind == physical.DefaultProvider {
				return false
			}
			// SQLite appends an ALTER TABLE column. Inserting a semantic field at
			// an earlier physical ordinal requires a rebuild to preserve catalog
			// order and therefore the physical fingerprint.
			return column.Ordinal == uint32(len(before.Columns)) && (column.Nullable || column.Default.Kind == physical.DefaultLiteral)
		}
	}
	_ = before
	return false
}

func sqliteConcurrencyOperation(schema physical.PhysicalSchema, operation migration.Operation) bool {
	if operation.Kind != migration.InitializeConcurrencyColumn && operation.Kind != migration.ValidateConstraint {
		return false
	}
	field := ir.FieldID(operation.ObjectID)
	for _, table := range schema.Tables {
		if table.OptimisticConcurrency == nil || *table.OptimisticConcurrency != field {
			continue
		}
		column, exists := findColumnByID(table, field)
		return exists && !column.Nullable && column.Storage == (physical.StorageType{Kind: physical.StorageSQLiteInteger}) && column.Default.Kind == physical.DefaultNone && column.Generated == nil && column.Collation == nil
	}
	return false
}

func buildTableRebuild(before, after physical.PhysicalTable, fingerprint migration.Digest) (TableRebuild, error) {
	oldColumns := map[ir.FieldID]physical.PhysicalColumn{}
	for _, column := range before.Columns {
		oldColumns[column.ID] = column
	}
	rebuild := TableRebuild{TableID: after.ID, SourceTableName: before.Name, TemporaryName: rebuildTemporaryName(after, fingerprint), DesiredTable: after}
	for _, column := range after.Columns {
		old, exists := oldColumns[column.ID]
		if !exists {
			if after.OptimisticConcurrency != nil && *after.OptimisticConcurrency == column.ID && column.Generated == nil && !column.Nullable && column.Default.Kind == physical.DefaultNone {
				rebuild.Columns = append(rebuild.Columns, ColumnCopy{FieldID: column.ID, Destination: column.Name, InitializeConcurrency: true})
				continue
			}
			if column.Generated == nil && !column.Nullable && column.Default.Kind == physical.DefaultNone {
				return TableRebuild{}, fmt.Errorf("table %s adds required field %s without a reviewed default/backfill", after.ID, column.ID)
			}
			continue
		}
		if !reflect.DeepEqual(old.Storage, column.Storage) && !migration.SQLiteStringWidening(old.Storage, column.Storage) {
			return TableRebuild{}, fmt.Errorf("table %s field %s changes storage and requires an explicit reviewed cast", after.ID, column.ID)
		}
		if column.Generated != nil {
			continue
		}
		rebuild.Columns = append(rebuild.Columns, ColumnCopy{FieldID: column.ID, Source: old.Name, Destination: column.Name})
	}
	if len(rebuild.Columns) == 0 {
		return TableRebuild{}, fmt.Errorf("table %s rebuild has no explicit writable field mapping", after.ID)
	}
	return rebuild, nil
}

func rebuildTemporaryName(table physical.PhysicalTable, fingerprint migration.Digest) physical.PhysicalName {
	prefix := make([]byte, 0, 20)
	for _, value := range []byte(strings.ToLower(string(table.Name))) {
		if (value >= 'a' && value <= 'z') || (value >= '0' && value <= '9') || value == '_' {
			prefix = append(prefix, value)
		}
		if len(prefix) == 20 {
			break
		}
	}
	if len(prefix) == 0 {
		prefix = []byte("table")
	}
	sum := sha256.Sum256([]byte(string(table.ID) + "\x00" + string(fingerprint)))
	return physical.PhysicalName("_golem_tmp_" + string(prefix) + "_" + hex.EncodeToString(sum[:6]))
}

func renderCompleteTable(table physical.PhysicalTable, tables map[ir.ModelID]physical.PhysicalTable) ([]string, error) {
	statement, err := renderTable(table, tables)
	if err != nil {
		return nil, err
	}
	statements := []string{statement}
	for _, index := range table.Indexes {
		rendered, renderErr := renderIndex(table, index)
		if renderErr != nil {
			return nil, renderErr
		}
		statements = append(statements, rendered)
	}
	return statements, nil
}

func renderRebuild(before, after physical.PhysicalTable, tables map[ir.ModelID]physical.PhysicalTable, rebuild TableRebuild) ([]string, error) {
	temporary := after
	temporary.Name = rebuild.TemporaryName
	create, err := renderTable(temporary, tables)
	if err != nil {
		return nil, err
	}
	destinations := make([]string, len(rebuild.Columns))
	sources := make([]string, len(rebuild.Columns))
	for index, column := range rebuild.Columns {
		destinations[index] = physical.QuoteIdentifier(column.Destination)
		if column.InitializeConcurrency {
			sources[index] = "1"
		} else {
			sources[index] = physical.QuoteIdentifier(column.Source)
		}
	}
	statements := []string{
		create,
		"INSERT INTO " + physical.QuoteIdentifier(rebuild.TemporaryName) + " (" + strings.Join(destinations, ", ") + ") SELECT " + strings.Join(sources, ", ") + " FROM " + physical.QuoteIdentifier(before.Name),
		"DROP TABLE " + physical.QuoteIdentifier(before.Name),
		"ALTER TABLE " + physical.QuoteIdentifier(rebuild.TemporaryName) + " RENAME TO " + physical.QuoteIdentifier(after.Name),
	}
	for _, index := range after.Indexes {
		rendered, renderErr := renderIndex(after, index)
		if renderErr != nil {
			return nil, renderErr
		}
		statements = append(statements, rendered)
	}
	return statements, nil
}

func renderDirectOperation(operation migration.Operation, beforeTables, afterTables map[ir.ModelID]physical.PhysicalTable, tableID ir.ModelID) ([]string, error) {
	before, hadBefore := beforeTables[tableID]
	after, hasAfter := afterTables[tableID]
	switch operation.Kind {
	case migration.DropTable:
		if !hadBefore {
			return nil, fmt.Errorf("drop table target is absent")
		}
		return []string{"DROP TABLE " + physical.QuoteIdentifier(before.Name)}, nil
	case migration.RenameTable:
		return []string{"ALTER TABLE " + physical.QuoteIdentifier(before.Name) + " RENAME TO " + physical.QuoteIdentifier(after.Name)}, nil
	case migration.RenameColumn:
		old, oldOK := findColumnByID(before, ir.FieldID(operation.ObjectID))
		current, currentOK := findColumnByID(after, ir.FieldID(operation.ObjectID))
		if !oldOK || !currentOK {
			return nil, fmt.Errorf("rename column target is absent")
		}
		return []string{"ALTER TABLE " + physical.QuoteIdentifier(after.Name) + " RENAME COLUMN " + physical.QuoteIdentifier(old.Name) + " TO " + physical.QuoteIdentifier(current.Name)}, nil
	case migration.AddColumn:
		column, ok := findColumnByID(after, ir.FieldID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("add column target is absent")
		}
		columns := map[ir.FieldID]physical.PhysicalColumn{}
		for _, value := range after.Columns {
			columns[value.ID] = value
		}
		rendered, err := renderColumn(column, columns)
		if err != nil {
			return nil, err
		}
		return []string{"ALTER TABLE " + physical.QuoteIdentifier(after.Name) + " ADD COLUMN " + rendered}, nil
	case migration.CreateIndex:
		index, ok := findPhysicalIndex(after, ir.IndexID(operation.ObjectID))
		if !ok || !hasAfter {
			return nil, fmt.Errorf("create index target is absent")
		}
		rendered, err := renderIndex(after, index)
		return []string{rendered}, err
	case migration.DropIndex:
		index, ok := findPhysicalIndex(before, ir.IndexID(operation.ObjectID))
		if !ok {
			return nil, fmt.Errorf("drop index target is absent")
		}
		return []string{"DROP INDEX " + physical.QuoteIdentifier(index.Name)}, nil
	case migration.RenameIndex:
		old, oldOK := findPhysicalIndex(before, ir.IndexID(operation.ObjectID))
		current, currentOK := findPhysicalIndex(after, ir.IndexID(operation.ObjectID))
		if !oldOK || !currentOK {
			return nil, fmt.Errorf("rename index target is absent")
		}
		rendered, err := renderIndex(after, current)
		return []string{"DROP INDEX " + physical.QuoteIdentifier(old.Name), rendered}, err
	default:
		return nil, fmt.Errorf("operation kind %s was not lowered", operation.Kind)
	}
}

func operationOwners(before, after physical.PhysicalSchema) (map[migration.OperationID]ir.ModelID, error) {
	objectOwners := map[string]ir.ModelID{}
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
		for _, foreignKey := range table.ForeignKeys {
			ids = append(ids, string(foreignKey.ID))
		}
		for _, check := range table.Checks {
			ids = append(ids, string(check.ID))
		}
		for _, index := range table.Indexes {
			ids = append(ids, string(index.ID))
		}
		for _, id := range ids {
			if owner, exists := objectOwners[id]; exists && owner != table.ID {
				return fmt.Errorf("sqlite migration stable object ID %s has multiple table owners", id)
			}
			objectOwners[id] = table.ID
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
	plan, err := migration.DiffReviewed(before, after)
	if err != nil {
		return nil, err
	}
	result := map[migration.OperationID]ir.ModelID{}
	for _, operation := range plan.Operations {
		if operation.Kind == migration.RecordSchemaVersion || operation.Kind == migration.AddSystemObject || operation.Kind == migration.CreateProviderExtension || operation.Kind == migration.DropProviderExtension || operation.Kind == migration.UpgradeSemanticState {
			continue
		}
		owner, exists := objectOwners[operation.ObjectID]
		if !exists {
			return nil, fmt.Errorf("sqlite migration object %s has no table owner", operation.ObjectID)
		}
		result[operation.ID] = owner
	}
	return result, nil
}

func findSystemObject(system physical.SystemSchema, id ir.ObjectID) (physical.SystemObject, bool) {
	for _, object := range system.Objects {
		if object.ID == id {
			return object, true
		}
	}
	return physical.SystemObject{}, false
}

func sqliteRegisteredAdditiveSystemObject(object physical.SystemObject) bool {
	return physical.IsDataIncarnationSystemObjectV1(object) || physical.IsOutboxSystemObjectV1(object) || physical.IsOutboxDeliverySystemObjectV1(object) || physical.IsUpsertGuardSystemObjectV1(object)
}

func sqliteOutboxDeliveryBackfill(system physical.SystemSchema) string {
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
	return "INSERT OR IGNORE INTO " + physical.QuoteIdentifier(delivery) + " (" + physical.QuoteIdentifier("causation_id") + "," + physical.QuoteIdentifier("status") + "," + physical.QuoteIdentifier("first_recorded_at") + "," + physical.QuoteIdentifier("attempt_count") + "," + physical.QuoteIdentifier("available_at") + "," + physical.QuoteIdentifier("updated_at") + ") SELECT " + physical.QuoteIdentifier("causation_id") + ",'pending',MIN(" + physical.QuoteIdentifier("recorded_at") + "),0,MIN(" + physical.QuoteIdentifier("recorded_at") + "),MIN(" + physical.QuoteIdentifier("recorded_at") + ") FROM " + physical.QuoteIdentifier(outbox) + " GROUP BY " + physical.QuoteIdentifier("causation_id")
}

func tableMap(tables []physical.PhysicalTable) map[ir.ModelID]physical.PhysicalTable {
	result := make(map[ir.ModelID]physical.PhysicalTable, len(tables))
	for _, table := range tables {
		result[table.ID] = table
	}
	return result
}

func findColumnByID(table physical.PhysicalTable, id ir.FieldID) (physical.PhysicalColumn, bool) {
	for _, column := range table.Columns {
		if column.ID == id {
			return column, true
		}
	}
	return physical.PhysicalColumn{}, false
}

func findPhysicalIndex(table physical.PhysicalTable, id ir.IndexID) (physical.PhysicalIndex, bool) {
	for _, index := range table.Indexes {
		if index.ID == id {
			return index, true
		}
	}
	return physical.PhysicalIndex{}, false
}

type ledgerRow struct {
	MigrationID               string `db:"migration_id"`
	ParentChainHash           string `db:"parent_chain_hash"`
	ChainHash                 string `db:"chain_hash"`
	FileChecksums             string `db:"file_checksums"`
	BeforePhysicalFingerprint string `db:"before_physical_fingerprint"`
	AfterPhysicalFingerprint  string `db:"after_physical_fingerprint"`
	Phases                    string `db:"phases"`
	AppliedAt                 string `db:"applied_at"`
}

type ledgerFileJSON struct {
	Path   string           `json:"path"`
	SHA256 migration.Digest `json:"sha256"`
}
type ledgerPhaseJSON struct {
	Ordinal          uint32                `json:"ordinal"`
	Status           migration.PhaseStatus `json:"status"`
	AfterFingerprint migration.Digest      `json:"afterFingerprint"`
}

func readLedger(ctx context.Context, database catalogQuerier) ([]migration.LedgerEntry, error) {
	return readLedgerNamed(ctx, database, "_golem_migrations")
}

func readLedgerNamed(ctx context.Context, database catalogQuerier, name physical.PhysicalName) ([]migration.LedgerEntry, error) {
	var rows []ledgerRow
	statement := "SELECT migration_id,parent_chain_hash,chain_hash,file_checksums,before_physical_fingerprint,after_physical_fingerprint,phases,applied_at FROM " + physical.QuoteIdentifier(name) + " ORDER BY migration_id"
	if err := database.SelectContext(ctx, &rows, statement); err != nil {
		return nil, fmt.Errorf("sqlite ledger read: %w", err)
	}
	byParent := map[migration.Digest]ledgerRow{}
	for _, row := range rows {
		parent := migration.Digest(row.ParentChainHash)
		if _, duplicate := byParent[parent]; duplicate {
			return nil, fmt.Errorf("sqlite ledger has a branch at parent hash %q", parent)
		}
		byParent[parent] = row
	}
	result := make([]migration.LedgerEntry, 0, len(rows))
	parent := migration.Digest("")
	for len(result) < len(rows) {
		row, exists := byParent[parent]
		if !exists {
			return nil, fmt.Errorf("sqlite ledger chain is disconnected")
		}
		entry, err := decodeLedgerRow(row)
		if err != nil {
			return nil, err
		}
		result = append(result, entry)
		delete(byParent, parent)
		parent = entry.ChainHash
	}
	return result, nil
}

func decodeLedgerRow(row ledgerRow) (migration.LedgerEntry, error) {
	var filesJSON []ledgerFileJSON
	if err := decodeCanonicalJSON(row.FileChecksums, &filesJSON); err != nil {
		return migration.LedgerEntry{}, fmt.Errorf("sqlite ledger migration %s file checksums: %w", row.MigrationID, err)
	}
	var phasesJSON []ledgerPhaseJSON
	if err := decodeCanonicalJSON(row.Phases, &phasesJSON); err != nil {
		return migration.LedgerEntry{}, fmt.Errorf("sqlite ledger migration %s phases: %w", row.MigrationID, err)
	}
	appliedAt, err := time.Parse(time.RFC3339Nano, row.AppliedAt)
	if err != nil {
		return migration.LedgerEntry{}, fmt.Errorf("sqlite ledger migration %s applied_at: %w", row.MigrationID, err)
	}
	entry := migration.LedgerEntry{MigrationID: migration.MigrationID(row.MigrationID), ParentChainHash: migration.Digest(row.ParentChainHash), ChainHash: migration.Digest(row.ChainHash), BeforePhysical: migration.Digest(row.BeforePhysicalFingerprint), AfterPhysical: migration.Digest(row.AfterPhysicalFingerprint), AppliedAt: appliedAt}
	for _, file := range filesJSON {
		entry.Files = append(entry.Files, migration.FileChecksum{Path: file.Path, SHA256: file.SHA256})
	}
	for _, phase := range phasesJSON {
		entry.Phases = append(entry.Phases, migration.LedgerPhase{Ordinal: phase.Ordinal, Status: phase.Status, AfterFingerprint: phase.AfterFingerprint})
	}
	return entry, nil
}

func decodeCanonicalJSON(value string, target any) error {
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("trailing JSON value")
	}
	canonical, err := json.Marshal(target)
	if err != nil {
		return err
	}
	if !bytes.Equal(canonical, []byte(value)) {
		return fmt.Errorf("value is not canonical JSON")
	}
	return nil
}

func encodeLedger(entry migration.LedgerEntry) (string, string, error) {
	files := make([]ledgerFileJSON, len(entry.Files))
	for index, file := range entry.Files {
		files[index] = ledgerFileJSON{Path: file.Path, SHA256: file.SHA256}
	}
	phases := make([]ledgerPhaseJSON, len(entry.Phases))
	for index, phase := range entry.Phases {
		phases[index] = ledgerPhaseJSON{Ordinal: phase.Ordinal, Status: phase.Status, AfterFingerprint: phase.AfterFingerprint}
	}
	fileBytes, err := json.Marshal(files)
	if err != nil {
		return "", "", err
	}
	phaseBytes, err := json.Marshal(phases)
	if err != nil {
		return "", "", err
	}
	return string(fileBytes), string(phaseBytes), nil
}

func (provider *Provider) applyMigration(ctx context.Context, database *sqlx.DB, manifest migration.Manifest, files map[string][]byte) (resultErr error) {
	if database == nil {
		return fmt.Errorf("sqlite migration: database is nil")
	}
	if err := migration.VerifyManifest(manifest, files); err != nil {
		return fmt.Errorf("sqlite migration manifest: %w", err)
	}
	if err := provider.verifyReviewedSQL(manifest, files); err != nil {
		return err
	}
	if len(manifest.Entries) != 0 {
		if err := requireExactSemanticVectors(manifest.Entries[len(manifest.Entries)-1].AfterSnapshot); err != nil {
			return fmt.Errorf("sqlite migration manifest head: %w", err)
		}
	}
	if _, err := provider.probe(ctx, database); err != nil {
		return err
	}
	if err := refuseLiveLegacyVectorTables(ctx, database); err != nil {
		return err
	}
	connection, err := database.Connx(ctx)
	if err != nil {
		return fmt.Errorf("sqlite migration connection: %w", err)
	}
	defer connection.Close()
	ledgerExists, err := sqliteObjectExists(ctx, connection, "table", "_golem_migrations")
	if err != nil {
		return err
	}
	if !ledgerExists {
		if len(manifest.Entries) == 0 {
			return fmt.Errorf("sqlite migration has no reviewed entry for an empty database")
		}
		return provider.applyBootstrapMigration(ctx, connection, manifest)
	}

	ledger, err := readLedger(ctx, connection)
	if err != nil {
		return err
	}
	if len(ledger) > len(manifest.Entries) {
		return fmt.Errorf("sqlite migration ledger is ahead of reviewed manifest")
	}
	prefix := manifest
	prefix.Entries = manifest.Entries[:len(ledger)]
	if err := migration.VerifyLedger(prefix, ledger); err != nil {
		return fmt.Errorf("sqlite migration starting ledger: %w", err)
	}
	if len(ledger) == len(manifest.Entries) {
		return fmt.Errorf("sqlite migration has no unapplied reviewed entry")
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

	var foreignKeys int
	if err := connection.GetContext(ctx, &foreignKeys, "PRAGMA foreign_keys"); err != nil {
		return fmt.Errorf("sqlite migration read foreign_keys: %w", err)
	}
	if foreignKeys != 0 && foreignKeys != 1 {
		return fmt.Errorf("sqlite migration invalid foreign_keys state %d", foreignKeys)
	}
	if _, err := connection.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return fmt.Errorf("sqlite migration disable foreign_keys: %w", err)
	}
	defer func() {
		cleanup, cancel := sqliteCleanupContext(ctx)
		defer cancel()
		_, restoreErr := connection.ExecContext(cleanup, fmt.Sprintf("PRAGMA foreign_keys = %d", foreignKeys))
		if restoreErr == nil {
			var restored int
			restoreErr = connection.GetContext(cleanup, &restored, "PRAGMA foreign_keys")
			if restoreErr == nil && restored != foreignKeys {
				restoreErr = fmt.Errorf("restored state=%d want=%d", restored, foreignKeys)
			}
		}
		if restoreErr != nil && resultErr == nil {
			resultErr = fmt.Errorf("sqlite migration restore foreign_keys: %w", restoreErr)
		}
	}()

	migrationfailpoint.Reach(ctx, "before_first_phase")
	transaction, err := connection.BeginTxx(ctx, &sql.TxOptions{})
	if err != nil {
		return fmt.Errorf("sqlite migration BEGIN IMMEDIATE: %w", err)
	}
	defer transaction.Rollback()
	if _, err := transaction.ExecContext(ctx, "INSERT INTO _golem_migration_lock (lock_id) VALUES (1)"); err != nil {
		return fmt.Errorf("sqlite migration acquire lock: %w", err)
	}

	lockedLedger, err := readLedger(ctx, transaction)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(ledger, lockedLedger) {
		return fmt.Errorf("sqlite migration ledger changed before lock acquisition")
	}
	actualBefore, err := provider.introspectReviewedCatalog(ctx, transaction, beforeReviewed)
	if err != nil {
		return fmt.Errorf("sqlite migration starting introspection: %w", err)
	}
	if err := physical.CompareFingerprintDigest(actualBefore, string(entry.BeforePhysical)); err != nil {
		return fmt.Errorf("sqlite migration starting physical verification: %w", err)
	}

	previousIncarnation, err := beforeDataIncarnation(ctx, transaction, entry)
	if err != nil {
		return err
	}

	for _, guard := range plan.guards {
		if err := refuseUnmanagedStructuralDependents(ctx, transaction, entry.BeforeSnapshot, guard.tableID, guard.action); err != nil {
			return err
		}
	}
	for _, rebuild := range plan.Rebuilds {
		if err := refuseUnmanagedStructuralDependents(ctx, transaction, entry.BeforeSnapshot, rebuild.TableID, "rebuildTable"); err != nil {
			return err
		}
		var count int
		if err := transaction.GetContext(ctx, &count, "SELECT count(*) FROM (SELECT name FROM sqlite_schema UNION ALL SELECT name FROM sqlite_temp_schema) WHERE name = ?", string(rebuild.TemporaryName)); err != nil {
			return fmt.Errorf("sqlite migration temp collision check: %w", err)
		}
		if count != 0 {
			return fmt.Errorf("sqlite migration temporary object %s already exists", rebuild.TemporaryName)
		}
	}
	for stepIndex, step := range plan.steps {
		if step.correction != nil {
			if err := executeSQLiteDataCorrection(ctx, connection, transaction, entry, files, *step.correction); err != nil {
				return err
			}
			continue
		}
		if step.backfill != nil {
			if err := executeSQLiteReviewedBackfill(ctx, connection, entry, files, *step.backfill); err != nil {
				return err
			}
			continue
		}
		if step.validate != nil {
			if err := verifySQLiteBackfillPostcondition(ctx, transaction, entry.ID, *step.validate); err != nil {
				return err
			}
			continue
		}
		for statementIndex, statement := range step.statements {
			if _, err := transaction.ExecContext(ctx, executableStatement(statement)); err != nil {
				return fmt.Errorf("sqlite migration step %d statement %d: %w", stepIndex, statementIndex, err)
			}
		}
	}
	if err := verifyForeignKeys(ctx, transaction); err != nil {
		return err
	}
	if migration.IsDataCorrection(entry) {
		if _, err := rotateDataIncarnation(ctx, transaction, entry.AfterSnapshot.System, previousIncarnation); err != nil {
			return err
		}
	} else if err := applyDataIncarnation(ctx, transaction, entry, previousIncarnation); err != nil {
		return err
	}

	actualAfter, err := provider.introspectReviewedCatalog(ctx, transaction, afterReviewed)
	if err != nil {
		return fmt.Errorf("sqlite migration final introspection: %w", err)
	}
	if err := physical.CompareFingerprintDigest(actualAfter, string(entry.AfterPhysical)); err != nil {
		return fmt.Errorf("sqlite migration final physical verification: %w", err)
	}
	if err := physical.CompareFingerprints(entry.AfterSnapshot, actualAfter); err != nil {
		return fmt.Errorf("sqlite migration final verification: %w", err)
	}
	if err := analyzeSQLitePlanner(ctx, transaction); err != nil {
		return err
	}

	migrationfailpoint.Reach(ctx, "inside_transaction_before_ledger")
	if err := writeTerminalLedger(ctx, transaction, manifest, len(ledger), entry); err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, "DELETE FROM _golem_migration_lock WHERE lock_id = 1"); err != nil {
		return fmt.Errorf("sqlite migration release lock: %w", err)
	}
	migrationfailpoint.Reach(ctx, "inside_transaction_before_commit")
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("sqlite migration commit: %w", err)
	}
	migrationfailpoint.Reach(ctx, "after_phase_commit")
	return nil
}

func (provider *Provider) applyBootstrapMigration(ctx context.Context, connection *sqlx.Conn, manifest migration.Manifest) (resultErr error) {
	entry := manifest.Entries[0]
	semantic, err := reviewedEntryPlan(entry)
	if err != nil {
		return fmt.Errorf("sqlite initial migration %s semantic diff: %w", entry.ID, err)
	}
	if !semantic.Initial || semantic.Provider != ir.SQLite || !reflect.DeepEqual(semantic.Operations, entry.Operations) || !reflect.DeepEqual(semantic.Phases, entry.Phases) {
		return fmt.Errorf("sqlite initial migration %s lacks the exact reviewed bootstrap plan", entry.ID)
	}
	reviewed, err := reviewedInitial(entry)
	if err != nil {
		return err
	}
	script, err := provider.renderReviewedInitialSnapshot(reviewed)
	if err != nil {
		return err
	}
	var foreignKeys int
	if err := connection.GetContext(ctx, &foreignKeys, "PRAGMA foreign_keys"); err != nil {
		return fmt.Errorf("sqlite initial migration read foreign_keys: %w", err)
	}
	if _, err := connection.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return fmt.Errorf("sqlite initial migration disable foreign_keys: %w", err)
	}
	defer func() {
		cleanup, cancel := sqliteCleanupContext(ctx)
		defer cancel()
		_, restoreErr := connection.ExecContext(cleanup, fmt.Sprintf("PRAGMA foreign_keys = %d", foreignKeys))
		if restoreErr == nil {
			var restored int
			restoreErr = connection.GetContext(cleanup, &restored, "PRAGMA foreign_keys")
			if restoreErr == nil && restored != foreignKeys {
				restoreErr = fmt.Errorf("restored state=%d want=%d", restored, foreignKeys)
			}
		}
		if restoreErr != nil && resultErr == nil {
			resultErr = fmt.Errorf("sqlite initial migration restore foreign_keys: %w", restoreErr)
		}
	}()
	migrationfailpoint.Reach(ctx, "before_first_phase")
	transaction, err := connection.BeginTxx(ctx, &sql.TxOptions{})
	if err != nil {
		return fmt.Errorf("sqlite initial migration BEGIN IMMEDIATE: %w", err)
	}
	defer transaction.Rollback()
	var existing []schemaRow
	if err := transaction.SelectContext(ctx, &existing, "SELECT type,name,tbl_name,sql FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' AND type IN ('table','index','view','trigger')"); err != nil {
		return fmt.Errorf("sqlite initial migration inspect blank schema: %w", err)
	}
	if len(existing) != 0 {
		if ledgerExists, _ := sqliteObjectExists(ctx, transaction, "table", "_golem_migrations"); ledgerExists {
			ledger, ledgerErr := readLedger(ctx, transaction)
			if ledgerErr == nil && len(ledger) <= len(manifest.Entries) {
				prefix := manifest
				prefix.Entries = manifest.Entries[:len(ledger)]
				if migration.VerifyLedger(prefix, ledger) == nil {
					return fmt.Errorf("sqlite migration has no unapplied reviewed entry")
				}
			}
		}
		return fmt.Errorf("sqlite initial migration requires a truly blank managed namespace; found %s %s", existing[0].Type, existing[0].Name)
	}
	beforeReviewed, afterReviewed, err := reviewedEntrySnapshots(entry)
	if err != nil {
		return err
	}
	actualBefore, err := provider.introspectReviewedCatalog(ctx, transaction, beforeReviewed)
	if err != nil {
		return fmt.Errorf("sqlite initial migration starting introspection: %w", err)
	}
	if err := physical.CompareFingerprintDigest(actualBefore, string(entry.BeforePhysical)); err != nil {
		return fmt.Errorf("sqlite initial migration starting physical verification: %w", err)
	}
	previousIncarnation, err := beforeDataIncarnation(ctx, transaction, entry)
	if err != nil {
		return err
	}

	for index, statement := range script.statements {
		if _, err := transaction.ExecContext(ctx, executableStatement(statement)); err != nil {
			return fmt.Errorf("sqlite initial migration statement %d: %w", index, err)
		}
	}
	if _, err := transaction.ExecContext(ctx, "INSERT INTO _golem_migration_lock (lock_id) VALUES (1)"); err != nil {
		return fmt.Errorf("sqlite initial migration acquire lock: %w", err)
	}
	if err := verifyForeignKeys(ctx, transaction); err != nil {
		return err
	}
	if err := applyDataIncarnation(ctx, transaction, entry, previousIncarnation); err != nil {
		return err
	}

	actualAfter, err := provider.introspectReviewedCatalog(ctx, transaction, afterReviewed)
	if err != nil {
		return fmt.Errorf("sqlite initial migration final introspection: %w", err)
	}
	if err := physical.CompareFingerprintDigest(actualAfter, string(entry.AfterPhysical)); err != nil {
		return fmt.Errorf("sqlite initial migration final physical verification: %w", err)
	}
	if err := physical.CompareFingerprints(entry.AfterSnapshot, actualAfter); err != nil {
		return fmt.Errorf("sqlite initial migration final verification: %w", err)
	}
	if err := analyzeSQLitePlanner(ctx, transaction); err != nil {
		return err
	}
	migrationfailpoint.Reach(ctx, "inside_transaction_before_ledger")
	if err := writeTerminalLedger(ctx, transaction, manifest, 0, entry); err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, "DELETE FROM _golem_migration_lock WHERE lock_id = 1"); err != nil {
		return fmt.Errorf("sqlite initial migration release lock: %w", err)
	}
	migrationfailpoint.Reach(ctx, "inside_transaction_before_commit")
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("sqlite initial migration commit: %w", err)
	}
	migrationfailpoint.Reach(ctx, "after_phase_commit")
	return nil
}

func analyzeSQLitePlanner(ctx context.Context, transaction sqliteStatisticsExecutor) error {
	if _, err := ForgetShadowTableStatistics(ctx, transaction); err != nil {
		return fmt.Errorf("sqlite migration planner analysis: %w", err)
	}
	rows, err := transaction.QueryContext(ctx, `SELECT name FROM pragma_table_list WHERE schema='main' AND type='table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return fmt.Errorf("sqlite migration planner analysis: %w", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return fmt.Errorf("sqlite migration planner analysis: %w", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("sqlite migration planner analysis: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("sqlite migration planner analysis: %w", err)
	}
	for _, table := range tables {
		if _, err := transaction.ExecContext(ctx, "ANALYZE "+sqliteQuotedIdentifier(table)); err != nil {
			return fmt.Errorf("sqlite migration planner analysis: %w", err)
		}
	}
	return nil
}

func writeTerminalLedger(ctx context.Context, transaction *sqlx.Tx, manifest migration.Manifest, applied int, entry migration.ManifestEntry) error {
	ledgerEntry := migration.LedgerEntry{MigrationID: entry.ID, ParentChainHash: entry.ParentChainHash, ChainHash: entry.ChainHash, Files: append([]migration.FileChecksum(nil), entry.Files...), BeforePhysical: entry.BeforePhysical, AfterPhysical: entry.AfterPhysical, AppliedAt: time.Now().UTC()}
	for _, phase := range entry.Phases {
		ledgerEntry.Phases = append(ledgerEntry.Phases, migration.LedgerPhase{Ordinal: phase.Ordinal, Status: migration.PhaseApplied, AfterFingerprint: phase.AfterFingerprint})
	}
	fileChecksums, phases, err := encodeLedger(ledgerEntry)
	if err != nil {
		return fmt.Errorf("sqlite migration ledger encoding: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, "INSERT INTO _golem_migrations (migration_id,parent_chain_hash,chain_hash,file_checksums,before_physical_fingerprint,after_physical_fingerprint,phases,applied_at) VALUES (?,?,?,?,?,?,?,?)", string(ledgerEntry.MigrationID), string(ledgerEntry.ParentChainHash), string(ledgerEntry.ChainHash), fileChecksums, string(ledgerEntry.BeforePhysical), string(ledgerEntry.AfterPhysical), phases, ledgerEntry.AppliedAt.Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("sqlite migration ledger write: %w", err)
	}
	finalLedger, err := readLedger(ctx, transaction)
	if err != nil {
		return err
	}
	finalManifest := manifest
	finalManifest.Entries = manifest.Entries[:applied+1]
	if err := migration.VerifyLedger(finalManifest, finalLedger); err != nil {
		return fmt.Errorf("sqlite migration final ledger: %w", err)
	}
	return nil
}

func sqliteObjectExists(ctx context.Context, database interface {
	GetContext(context.Context, any, string, ...any) error
}, kind, name string) (bool, error) {
	var count int
	if err := database.GetContext(ctx, &count, "SELECT count(*) FROM sqlite_schema WHERE type = ? AND name = ?", kind, name); err != nil {
		return false, fmt.Errorf("sqlite migration inspect system object: %w", err)
	}
	return count != 0, nil
}

func refuseUnmanagedStructuralDependents(ctx context.Context, database *sqlx.Tx, before physical.PhysicalSchema, tableID ir.ModelID, action string) error {
	table, exists := tableMap(before.Tables)[tableID]
	if !exists {
		return fmt.Errorf("sqlite migration structural target table %s is absent from starting snapshot", tableID)
	}
	for _, unmanaged := range before.Unmanaged {
		if unmanaged.Kind != "trigger" && unmanaged.Kind != "view" {
			continue
		}
		var rows []schemaRow
		if err := database.SelectContext(ctx, &rows, "SELECT type,name,tbl_name,sql FROM sqlite_schema WHERE type = ? AND name = ?", unmanaged.Kind, string(unmanaged.Name)); err != nil {
			return fmt.Errorf("sqlite migration inspect unmanaged object %s: %w", unmanaged.Name, err)
		}
		for _, row := range rows {
			// SQLite reports a trigger's owning table structurally. Views carry
			// arbitrary SQL outside Golem's grammar, so a rebuild conservatively
			// refuses reviewed unmanaged views rather than guessing dependencies.
			if row.Type == "view" || (row.Type == "trigger" && row.Table == string(table.Name)) {
				return fmt.Errorf("sqlite migration %s table %s refuses unmanaged dependent %s %s", action, tableID, row.Type, row.Name)
			}
		}
	}
	return nil
}

func verifyForeignKeys(ctx context.Context, database interface {
	QueryxContext(context.Context, string, ...any) (*sqlx.Rows, error)
}) error {
	rows, err := database.QueryxContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("sqlite migration foreign_key_check: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("sqlite migration foreign_key_check reported a violation")
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlite migration foreign_key_check: %w", err)
	}
	return nil
}
