package sqlite

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/compiler/schemaexpr"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	"github.com/eleven-am/golem/go/internal/physical"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	sqlitevec "github.com/eleven-am/golem/go/internal/semantic/vector"
)

func (*Provider) renderInitial(schema physical.PhysicalSchema) (Script, error) {
	normalized, err := physical.Normalize(schema)
	if err != nil {
		return Script{}, err
	}
	if err := requireExactSemanticVectors(normalized); err != nil {
		return Script{}, err
	}
	return renderNormalizedInitial(normalized, false)
}

const legacyVectorTablePrefix = "CREATE VIRTUAL TABLE "

func executableStatement(statement string) string {
	name, rest, found := strings.Cut(strings.TrimPrefix(statement, legacyVectorTablePrefix), " USING vec0(")
	if !found || !strings.HasPrefix(statement, legacyVectorTablePrefix) || !strings.HasSuffix(rest, ")") {
		return statement
	}
	return "CREATE TABLE " + name + " (" + physical.QuoteIdentifier("record_key") + " TEXT PRIMARY KEY, " + physical.QuoteIdentifier("embedding") + " BLOB)"
}

func refuseLiveLegacyVectorTables(ctx context.Context, database catalogQuerier) error {
	var tables []string
	if err := database.SelectContext(ctx, &tables, `SELECT name FROM sqlite_schema WHERE type='table' AND sql LIKE '%USING vec0(%' ORDER BY name`); err != nil {
		return fmt.Errorf("sqlite legacy vector table check: %w", err)
	}
	if len(tables) != 0 {
		return sqlitevec.LegacyVectorTable(tables[0])
	}
	return nil
}

func requireExactSemanticVectors(schemas ...physical.PhysicalSchema) error {
	for _, schema := range schemas {
		if schema.Version == 1 && schema.CanonicalVersion == 1 {
			continue
		}
		for _, extension := range schema.Extensions {
			if extension.Kind != semanticcontract.IndexKind {
				continue
			}
			descriptor, err := semanticstorage.Decode(extension)
			if err != nil {
				return fmt.Errorf("sqlite semantic extension %s: %w", extension.ID, err)
			}
			if err := sqlitevec.RequireExactVectors(string(extension.ID), descriptor.StateVersion); err != nil {
				return err
			}
		}
	}
	return nil
}

type reviewedInitialSnapshot struct{ schema physical.PhysicalSchema }

func (*Provider) renderReviewedInitialSnapshot(reviewed reviewedInitialSnapshot) (Script, error) {
	schema := reviewed.schema
	var normalized physical.PhysicalSchema
	var err error
	if schema.Version == 1 && schema.CanonicalVersion == 1 {
		normalized, err = physical.NormalizeHistoricalV1(schema)
		if err == nil {
			// Released v1 extensions were metadata only. Semantic-index storage
			// DDL belongs to the current physical format and cannot be invented
			// while replaying immutable v1 history.
			normalized.Extensions = nil
		}
	} else {
		normalized, err = physical.Normalize(schema)
	}
	if err != nil {
		return Script{}, err
	}
	return renderNormalizedInitial(normalized, true)
}

func renderNormalizedInitial(normalized physical.PhysicalSchema, reviewedReplay bool) (Script, error) {
	if normalized.Provider.Provider != ir.SQLite {
		return Script{}, fmt.Errorf("sqlite render: physical provider is %s", normalized.Provider.Provider)
	}
	tables := make(map[ir.ModelID]physical.PhysicalTable, len(normalized.Tables))
	for _, table := range normalized.Tables {
		tables[table.ID] = table
	}
	statements := make([]string, 0, len(normalized.Tables)+len(normalized.System.Objects))
	for _, object := range normalized.System.Objects {
		statement, renderErr := renderSystemObject(object)
		if renderErr != nil {
			return Script{}, renderErr
		}
		statements = append(statements, statement)
		indexStatements, renderErr := renderSystemIndexes(object)
		if renderErr != nil {
			return Script{}, renderErr
		}
		statements = append(statements, indexStatements...)
	}
	if physical.HasRowVersion(normalized) {
		statements = append(statements, renderRowVersionCounter()...)
	}
	for _, table := range normalized.Tables {
		statement, renderErr := renderTable(table, tables)
		if renderErr != nil {
			return Script{}, renderErr
		}
		statements = append(statements, statement)
	}
	for _, table := range normalized.Tables {
		for _, index := range table.Indexes {
			statement, renderErr := renderIndex(table, index)
			if renderErr != nil {
				return Script{}, renderErr
			}
			statements = append(statements, statement)
		}
	}
	for _, extension := range normalized.Extensions {
		var rendered []string
		var renderErr error
		if extension.Kind == fulltextcontract.IndexKind {
			owner, exists := tables[extension.Owner.ModelID]
			if !exists {
				return Script{}, fmt.Errorf("sqlite render full-text extension %s: owner is absent", extension.ID)
			}
			rendered, renderErr = renderFullTextExtension(extension, owner)
		} else {
			rendered, renderErr = renderSemanticExtension(extension, reviewedReplay)
		}
		if renderErr != nil {
			return Script{}, renderErr
		}
		statements = append(statements, rendered...)
	}
	return Script{statements: statements}, nil
}

func renderSemanticExtension(extension physical.Extension, reviewedReplay bool) ([]string, error) {
	descriptor, err := semanticstorage.Decode(extension)
	if err != nil {
		return nil, fmt.Errorf("sqlite render semantic extension %s: %w", extension.ID, err)
	}
	state := physical.PhysicalName(string(descriptor.Storage) + "_state")
	vectors := physical.PhysicalName(string(descriptor.Storage) + "_vec")
	if len(descriptor.Identity) == 0 && !reviewedReplay {
		return nil, fmt.Errorf("sqlite render semantic extension %s: identity projection is absent", extension.ID)
	}
	identityColumns := make([]string, len(descriptor.Identity))
	identityKeys := make([]string, len(descriptor.Identity))
	for index, column := range descriptor.Identity {
		if !column.NotNull {
			return nil, fmt.Errorf("sqlite render semantic extension %s: identity column %q is nullable", extension.ID, column.Name)
		}
		identityColumns[index] = physical.QuoteIdentifier(column.Name) + " " + renderStorage(column.Storage) + " NOT NULL, "
		identityKeys[index] = physical.QuoteIdentifier(column.Name) + " ASC"
	}
	names := semanticStateIndexNames(descriptor)
	strikes := ""
	if descriptor.StateVersion >= semanticstorage.StateVersionStrikes {
		strikes = semanticStrikeColumnDefinition + ", "
	}
	statements := []string{
		"CREATE TABLE " + physical.QuoteIdentifier(state) + " (" +
			physical.QuoteIdentifier("record_key") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("source_hash") + " BLOB NOT NULL, " +
			physical.QuoteIdentifier("space_fingerprint") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("status") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("attempt_count") + " INTEGER NOT NULL DEFAULT 0, " +
			physical.QuoteIdentifier("error_code") + " TEXT, " +
			physical.QuoteIdentifier("updated_at") + " INTEGER NOT NULL, " +
			strings.Join(identityColumns, "") + strikes +
			"PRIMARY KEY (" + physical.QuoteIdentifier("record_key") + "), " +
			"CHECK (" + physical.QuoteIdentifier("status") + " IN ('pending','ready','failed')), " +
			"CHECK (" + physical.QuoteIdentifier("attempt_count") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("updated_at") + " >= 0)) STRICT",
	}
	if len(names) != 0 {
		statements = append(statements,
			"CREATE INDEX "+physical.QuoteIdentifier(names[0])+" ON "+physical.QuoteIdentifier(state)+" ("+strings.Join(identityKeys, ", ")+")",
			"CREATE INDEX "+physical.QuoteIdentifier(names[1])+" ON "+physical.QuoteIdentifier(state)+" ("+physical.QuoteIdentifier("record_key")+" ASC) WHERE "+physical.QuoteIdentifier("status")+" <> 'ready'",
		)
	}
	if descriptor.StateVersion >= semanticstorage.StateVersionExactVectors {
		statements = append(statements, renderExactVectorTable(vectors, descriptor.Dimensions))
	} else {
		statements = append(statements, "CREATE VIRTUAL TABLE "+physical.QuoteIdentifier(vectors)+" USING vec0("+
			"record_key TEXT PRIMARY KEY, "+
			"embedding float["+strconv.Itoa(int(descriptor.Dimensions))+"] distance_metric=cosine)")
	}
	return statements, nil
}

const semanticStrikeColumnDefinition = `"ambiguous_strikes" INTEGER NOT NULL DEFAULT 0 CHECK ("ambiguous_strikes" >= 0)`

func renderExactVectorTable(name physical.PhysicalName, dimensions uint16) string {
	return "CREATE TABLE " + physical.QuoteIdentifier(name) + " (" +
		physical.QuoteIdentifier("record_key") + " TEXT NOT NULL PRIMARY KEY, " +
		physical.QuoteIdentifier("embedding") + " BLOB NOT NULL, " +
		"CHECK (length(" + physical.QuoteIdentifier("embedding") + ") = " + strconv.Itoa(int(dimensions)*4) + ")) STRICT"
}

func renderSemanticStateUpgrade(before, after physical.Extension) ([]string, error) {
	previous, err := semanticstorage.Decode(before)
	if err != nil {
		return nil, fmt.Errorf("sqlite render semantic state upgrade %s: %w", before.ID, err)
	}
	next, err := semanticstorage.Decode(after)
	if err != nil {
		return nil, fmt.Errorf("sqlite render semantic state upgrade %s: %w", after.ID, err)
	}
	if !semanticstorage.RegisteredStateUpgrade(previous, next) {
		return nil, fmt.Errorf("sqlite render semantic state upgrade %s: transition %d to %d is not a registered upgrade", after.ID, previous.StateVersion, next.StateVersion)
	}
	statements := []string(nil)
	if previous.StateVersion < semanticstorage.StateVersionStrikes && next.StateVersion >= semanticstorage.StateVersionStrikes {
		statements = append(statements, "ALTER TABLE "+physical.QuoteIdentifier(physical.PhysicalName(string(next.Storage)+"_state"))+" ADD COLUMN "+semanticStrikeColumnDefinition)
	}
	if previous.StateVersion < semanticstorage.StateVersionExactVectors && next.StateVersion >= semanticstorage.StateVersionExactVectors {
		state := physical.PhysicalName(string(next.Storage) + "_state")
		vectors := physical.PhysicalName(string(next.Storage) + "_vec")
		temporary := physical.PhysicalName(string(vectors) + "_exact_upgrade")
		statements = append(statements,
			"UPDATE "+physical.QuoteIdentifier(state)+" SET "+physical.QuoteIdentifier("status")+"='pending', "+physical.QuoteIdentifier("attempt_count")+"=0, "+physical.QuoteIdentifier("error_code")+"=NULL, "+physical.QuoteIdentifier("ambiguous_strikes")+"=0",
			renderExactVectorTable(temporary, next.Dimensions),
			"DROP TABLE "+physical.QuoteIdentifier(vectors),
			"ALTER TABLE "+physical.QuoteIdentifier(temporary)+" RENAME TO "+physical.QuoteIdentifier(vectors),
		)
	}
	return statements, nil
}

// semanticStateIndexNames returns the identity and staleness index names of one
// semantic shadow state table in the exact order renderSemanticExtension emits
// their CREATE statements.
func semanticStateIndexNames(descriptor semanticstorage.Descriptor) []physical.PhysicalName {
	if len(descriptor.Identity) == 0 {
		return nil
	}
	return []physical.PhysicalName{
		physical.PhysicalName(string(descriptor.Storage) + "_state_identity"),
		physical.PhysicalName(string(descriptor.Storage) + "_state_stale"),
	}
}

func renderSystemObject(object physical.SystemObject) (string, error) {
	if object.Version != 1 {
		return "", fmt.Errorf("sqlite render: unsupported system object %s version %d", object.Kind, object.Version)
	}
	switch object.Kind {
	case physical.SystemDataIncarnation:
		return renderDataIncarnation(object.Name), nil
	case physical.SystemMigrationLedger:
		return "CREATE TABLE " + physical.QuoteIdentifier(object.Name) + " (" +
			physical.QuoteIdentifier("migration_id") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("parent_chain_hash") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("chain_hash") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("file_checksums") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("before_physical_fingerprint") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("after_physical_fingerprint") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("phases") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("applied_at") + " TEXT NOT NULL, PRIMARY KEY (" + physical.QuoteIdentifier("migration_id") + ")) STRICT", nil
	case physical.SystemMigrationLock:
		return "CREATE TABLE " + physical.QuoteIdentifier(object.Name) + " (" + physical.QuoteIdentifier("lock_id") + " INTEGER NOT NULL, PRIMARY KEY (" + physical.QuoteIdentifier("lock_id") + "), CHECK (" + physical.QuoteIdentifier("lock_id") + " = 1)) STRICT", nil
	case physical.SystemOutbox:
		return "CREATE TABLE " + physical.QuoteIdentifier(object.Name) + " (" +
			physical.QuoteIdentifier("event_id") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("fact_version") + " INTEGER NOT NULL, " +
			physical.QuoteIdentifier("codec_identity") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("generation_fingerprint") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("model_id") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("action") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("before_identity") + " BLOB, " +
			physical.QuoteIdentifier("after_identity") + " BLOB, " +
			physical.QuoteIdentifier("causation_id") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("transaction_ordinal") + " INTEGER NOT NULL, " +
			physical.QuoteIdentifier("metadata") + " BLOB NOT NULL, " +
			physical.QuoteIdentifier("delete_snapshot") + " BLOB, " +
			physical.QuoteIdentifier("recorded_at") + " INTEGER NOT NULL, " +
			"PRIMARY KEY (" + physical.QuoteIdentifier("event_id") + "), " +
			"UNIQUE (" + physical.QuoteIdentifier("causation_id") + ", " + physical.QuoteIdentifier("transaction_ordinal") + "), " +
			"CHECK (" + physical.QuoteIdentifier("fact_version") + " > 0), " +
			"CHECK (" + physical.QuoteIdentifier("transaction_ordinal") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("action") + " IN ('created','updated','deleted')), " +
			"CHECK ((" + physical.QuoteIdentifier("action") + " = 'created' AND " + physical.QuoteIdentifier("before_identity") + " IS NULL AND " + physical.QuoteIdentifier("after_identity") + " IS NOT NULL) OR (" + physical.QuoteIdentifier("action") + " = 'updated' AND " + physical.QuoteIdentifier("before_identity") + " IS NOT NULL AND " + physical.QuoteIdentifier("after_identity") + " IS NOT NULL) OR (" + physical.QuoteIdentifier("action") + " = 'deleted' AND " + physical.QuoteIdentifier("before_identity") + " IS NOT NULL AND " + physical.QuoteIdentifier("after_identity") + " IS NULL))) STRICT", nil
	case physical.SystemOutboxDelivery:
		return "CREATE TABLE " + physical.QuoteIdentifier(object.Name) + " (" +
			physical.QuoteIdentifier("causation_id") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("status") + " TEXT NOT NULL, " +
			physical.QuoteIdentifier("first_recorded_at") + " INTEGER NOT NULL, " +
			physical.QuoteIdentifier("attempt_count") + " INTEGER NOT NULL, " +
			physical.QuoteIdentifier("available_at") + " INTEGER NOT NULL, " +
			physical.QuoteIdentifier("lease_token") + " TEXT, " +
			physical.QuoteIdentifier("lease_until") + " INTEGER, " +
			physical.QuoteIdentifier("delivered_at") + " INTEGER, " +
			physical.QuoteIdentifier("last_failure_code") + " TEXT, " +
			physical.QuoteIdentifier("blocked_at") + " INTEGER, " +
			physical.QuoteIdentifier("retired_at") + " INTEGER, " +
			physical.QuoteIdentifier("updated_at") + " INTEGER NOT NULL, " +
			"PRIMARY KEY (" + physical.QuoteIdentifier("causation_id") + "), " +
			"CHECK (length(" + physical.QuoteIdentifier("causation_id") + ") = 36 AND " + physical.QuoteIdentifier("causation_id") + " NOT GLOB '*[^0-9a-f-]*' AND substr(" + physical.QuoteIdentifier("causation_id") + ",9,1) = '-' AND substr(" + physical.QuoteIdentifier("causation_id") + ",14,1) = '-' AND substr(" + physical.QuoteIdentifier("causation_id") + ",19,1) = '-' AND substr(" + physical.QuoteIdentifier("causation_id") + ",24,1) = '-' AND length(replace(" + physical.QuoteIdentifier("causation_id") + ",'-','')) = 32), " +
			"CHECK (" + physical.QuoteIdentifier("status") + " IN ('pending','leased','delivered','blocked','retired')), " +
			"CHECK (" + physical.QuoteIdentifier("attempt_count") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("first_recorded_at") + " >= 0 AND " + physical.QuoteIdentifier("available_at") + " >= 0 AND " + physical.QuoteIdentifier("updated_at") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("lease_token") + " IS NULL OR (length(" + physical.QuoteIdentifier("lease_token") + ") = 36 AND " + physical.QuoteIdentifier("lease_token") + " NOT GLOB '*[^0-9a-f-]*' AND substr(" + physical.QuoteIdentifier("lease_token") + ",9,1) = '-' AND substr(" + physical.QuoteIdentifier("lease_token") + ",14,1) = '-' AND substr(" + physical.QuoteIdentifier("lease_token") + ",19,1) = '-' AND substr(" + physical.QuoteIdentifier("lease_token") + ",24,1) = '-' AND length(replace(" + physical.QuoteIdentifier("lease_token") + ",'-','')) = 32)), " +
			"CHECK (" + physical.QuoteIdentifier("lease_until") + " IS NULL OR " + physical.QuoteIdentifier("lease_until") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("delivered_at") + " IS NULL OR " + physical.QuoteIdentifier("delivered_at") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("blocked_at") + " IS NULL OR " + physical.QuoteIdentifier("blocked_at") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("retired_at") + " IS NULL OR " + physical.QuoteIdentifier("retired_at") + " >= 0), " +
			"CHECK (" + physical.QuoteIdentifier("last_failure_code") + " IS NULL OR (length(" + physical.QuoteIdentifier("last_failure_code") + ") BETWEEN 1 AND 128 AND substr(" + physical.QuoteIdentifier("last_failure_code") + ",1,1) GLOB '[a-z0-9]' AND " + physical.QuoteIdentifier("last_failure_code") + " NOT GLOB '*[^a-z0-9._-]*')), " +
			"CHECK ((" + physical.QuoteIdentifier("status") + " = 'pending' AND " + physical.QuoteIdentifier("lease_token") + " IS NULL AND " + physical.QuoteIdentifier("lease_until") + " IS NULL AND " + physical.QuoteIdentifier("delivered_at") + " IS NULL AND " + physical.QuoteIdentifier("blocked_at") + " IS NULL AND " + physical.QuoteIdentifier("retired_at") + " IS NULL) OR (" + physical.QuoteIdentifier("status") + " = 'leased' AND " + physical.QuoteIdentifier("lease_token") + " IS NOT NULL AND " + physical.QuoteIdentifier("lease_until") + " IS NOT NULL AND " + physical.QuoteIdentifier("delivered_at") + " IS NULL AND " + physical.QuoteIdentifier("blocked_at") + " IS NULL AND " + physical.QuoteIdentifier("retired_at") + " IS NULL) OR (" + physical.QuoteIdentifier("status") + " = 'delivered' AND " + physical.QuoteIdentifier("lease_token") + " IS NULL AND " + physical.QuoteIdentifier("lease_until") + " IS NULL AND " + physical.QuoteIdentifier("delivered_at") + " IS NOT NULL AND " + physical.QuoteIdentifier("blocked_at") + " IS NULL AND " + physical.QuoteIdentifier("retired_at") + " IS NULL) OR (" + physical.QuoteIdentifier("status") + " = 'blocked' AND " + physical.QuoteIdentifier("lease_token") + " IS NULL AND " + physical.QuoteIdentifier("lease_until") + " IS NULL AND " + physical.QuoteIdentifier("delivered_at") + " IS NULL AND " + physical.QuoteIdentifier("blocked_at") + " IS NOT NULL AND " + physical.QuoteIdentifier("retired_at") + " IS NULL AND " + physical.QuoteIdentifier("last_failure_code") + " IS NOT NULL) OR (" + physical.QuoteIdentifier("status") + " = 'retired' AND " + physical.QuoteIdentifier("lease_token") + " IS NULL AND " + physical.QuoteIdentifier("lease_until") + " IS NULL AND " + physical.QuoteIdentifier("delivered_at") + " IS NULL AND " + physical.QuoteIdentifier("blocked_at") + " IS NULL AND " + physical.QuoteIdentifier("retired_at") + " IS NOT NULL))) STRICT", nil
	case physical.SystemUpsertGuard:
		return "CREATE TABLE " + physical.QuoteIdentifier(object.Name) + " (" + physical.QuoteIdentifier("guard_token") + " BLOB NOT NULL, PRIMARY KEY (" + physical.QuoteIdentifier("guard_token") + ")) STRICT", nil
	default:
		return "", fmt.Errorf("sqlite render: unsupported system object kind %q", object.Kind)
	}
}

func renderRowVersionCounter() []string {
	name := physical.QuoteIdentifier(physical.RowVersionObject)
	return []string{
		"CREATE TABLE IF NOT EXISTS " + name + " (" + physical.QuoteIdentifier("value") + " INTEGER NOT NULL CHECK (" + physical.QuoteIdentifier("value") + " >= 0)) STRICT",
		"INSERT INTO " + name + " (" + physical.QuoteIdentifier("value") + ") SELECT 0 WHERE NOT EXISTS (SELECT 1 FROM " + name + ")",
	}
}

func renderSystemIndexes(object physical.SystemObject) ([]string, error) {
	if object.Version != 1 {
		return nil, fmt.Errorf("sqlite render: unsupported system object %s version %d", object.Kind, object.Version)
	}
	switch object.Kind {
	case physical.SystemOutbox:
		return []string{"CREATE INDEX " + physical.QuoteIdentifier("_golem_outbox_pending") + " ON " + physical.QuoteIdentifier(object.Name) + " (" + physical.QuoteIdentifier("recorded_at") + ", " + physical.QuoteIdentifier("event_id") + ")"}, nil
	case physical.SystemOutboxDelivery:
		return []string{"CREATE INDEX " + physical.QuoteIdentifier("_golem_outbox_delivery_pending") + " ON " + physical.QuoteIdentifier(object.Name) + " (" + physical.QuoteIdentifier("status") + ", " + physical.QuoteIdentifier("available_at") + ", " + physical.QuoteIdentifier("first_recorded_at") + ", " + physical.QuoteIdentifier("causation_id") + ")"}, nil
	default:
		return nil, nil
	}
}

func renderedSystemIndexNames(object physical.SystemObject) []string {
	switch object.Kind {
	case physical.SystemOutbox:
		return []string{"_golem_outbox_pending"}
	case physical.SystemOutboxDelivery:
		return []string{"_golem_outbox_delivery_pending"}
	default:
		return nil
	}
}

func renderTable(table physical.PhysicalTable, tables map[ir.ModelID]physical.PhysicalTable) (string, error) {
	columns := make(map[ir.FieldID]physical.PhysicalColumn, len(table.Columns))
	for _, column := range table.Columns {
		columns[column.ID] = column
	}
	parts := make([]string, 0, len(table.Columns)+1+len(table.Uniques)+len(table.ForeignKeys)+len(table.Checks))
	for _, column := range table.Columns {
		rendered, err := renderColumn(column, columns)
		if err != nil {
			return "", fmt.Errorf("sqlite render table=%s column=%s: %w", table.ID, column.ID, err)
		}
		parts = append(parts, rendered)
	}
	if table.PrimaryKey != nil {
		rendered, err := renderKey("PRIMARY KEY", *table.PrimaryKey, columns)
		if err != nil {
			return "", err
		}
		parts = append(parts, rendered)
	}
	for _, key := range table.Uniques {
		rendered, err := renderKey("UNIQUE", key, columns)
		if err != nil {
			return "", err
		}
		parts = append(parts, rendered)
	}
	for _, foreignKey := range table.ForeignKeys {
		referenced, exists := tables[foreignKey.ReferencedTable]
		if !exists {
			return "", fmt.Errorf("sqlite render: referenced table %s not found", foreignKey.ReferencedTable)
		}
		referencedColumns := make(map[ir.FieldID]physical.PhysicalColumn, len(referenced.Columns))
		for _, column := range referenced.Columns {
			referencedColumns[column.ID] = column
		}
		local, err := renderFieldList(foreignKey.Columns, columns)
		if err != nil {
			return "", err
		}
		remote, err := renderFieldList(foreignKey.ReferencedColumns, referencedColumns)
		if err != nil {
			return "", err
		}
		parts = append(parts, "CONSTRAINT "+physical.QuoteIdentifier(foreignKey.Name)+" FOREIGN KEY ("+local+") REFERENCES "+physical.QuoteIdentifier(referenced.Name)+" ("+remote+") ON UPDATE "+renderAction(foreignKey.OnUpdate)+" ON DELETE "+renderAction(foreignKey.OnDelete)+renderDeferrability(foreignKey.Deferrable))
	}
	for _, check := range table.Checks {
		expression, err := renderExpression(check.Expression, columns)
		if err != nil {
			return "", fmt.Errorf("sqlite render check=%s: %w", check.ID, err)
		}
		parts = append(parts, "CONSTRAINT "+physical.QuoteIdentifier(check.Name)+" CHECK ("+expression+")")
	}
	return "CREATE TABLE " + physical.QuoteIdentifier(table.Name) + " (\n  " + strings.Join(parts, ",\n  ") + "\n) STRICT", nil
}

func renderColumn(column physical.PhysicalColumn, columns map[ir.FieldID]physical.PhysicalColumn) (string, error) {
	result := physical.QuoteIdentifier(column.Name) + " " + renderStorage(column.Storage)
	if !column.Nullable {
		result += " NOT NULL"
	}
	if column.Default.Kind == physical.DefaultLiteral {
		literal, err := renderLiteral(*column.Default.Literal)
		if err != nil {
			return "", err
		}
		result += " DEFAULT " + literal
	} else if column.Default.Kind == physical.DefaultProvider {
		if column.Default.Expression == nil || column.Default.Expression.Symbol == nil || column.Default.Expression.Symbol.Identity != "sqlite.identity" {
			return "", fmt.Errorf("unsupported provider default")
		}
	}
	if column.Generated != nil {
		expression, err := renderExpression(column.Generated.Expression, columns)
		if err != nil {
			return "", err
		}
		result += " GENERATED ALWAYS AS (" + expression + ") " + strings.ToUpper(string(column.Generated.Kind))
	}
	return result, nil
}

func renderKey(kind string, key physical.PhysicalKey, columns map[ir.FieldID]physical.PhysicalColumn) (string, error) {
	fields, err := renderFieldList(key.Columns, columns)
	if err != nil {
		return "", err
	}
	return "CONSTRAINT " + physical.QuoteIdentifier(key.Name) + " " + kind + " (" + fields + ")", nil
}

func renderIndex(table physical.PhysicalTable, index physical.PhysicalIndex) (string, error) {
	columns := make(map[ir.FieldID]physical.PhysicalColumn, len(table.Columns))
	for _, column := range table.Columns {
		columns[column.ID] = column
	}
	keys := make([]string, len(index.Keys))
	for keyIndex, key := range index.Keys {
		var rendered string
		if key.Column != nil {
			column, exists := columns[*key.Column]
			if !exists {
				return "", fmt.Errorf("sqlite render index=%s missing field=%s", index.ID, *key.Column)
			}
			rendered = physical.QuoteIdentifier(column.Name)
		} else {
			expression, err := renderExpression(*key.Expression, columns)
			if err != nil {
				return "", err
			}
			rendered = "(" + expression + ")"
		}
		if key.Direction == ir.SortDesc {
			rendered += " DESC"
		} else {
			rendered += " ASC"
		}
		keys[keyIndex] = rendered
	}
	result := "CREATE "
	if index.Unique {
		result += "UNIQUE "
	}
	result += "INDEX " + physical.QuoteIdentifier(index.Name) + " ON " + physical.QuoteIdentifier(table.Name) + " (" + strings.Join(keys, ", ") + ")"
	if index.Predicate != nil {
		predicate, err := renderExpression(*index.Predicate, columns)
		if err != nil {
			return "", err
		}
		result += " WHERE " + predicate
	}
	return result, nil
}

func renderExpression(expression physical.Expression, columns map[ir.FieldID]physical.PhysicalColumn) (string, error) {
	switch expression.Kind {
	case physical.ExpressionColumn:
		if expression.Column == nil {
			return "", fmt.Errorf("column expression has no field ID")
		}
		column, exists := columns[*expression.Column]
		if !exists {
			return "", fmt.Errorf("column %s not found", *expression.Column)
		}
		return physical.QuoteIdentifier(column.Name), nil
	case physical.ExpressionLiteral:
		if expression.Literal == nil {
			return "", fmt.Errorf("literal expression has no literal")
		}
		return renderLiteral(*expression.Literal)
	case physical.ExpressionOperator, physical.ExpressionFunction, physical.ExpressionCast:
		if expression.Symbol == nil {
			return "", fmt.Errorf("registered expression has no symbol")
		}
		operands := make([]string, len(expression.Operands))
		for index, operand := range expression.Operands {
			rendered, err := renderExpression(operand, columns)
			if err != nil {
				return "", err
			}
			operands[index] = rendered
		}
		return renderSymbol(expression.Symbol.Identity, operands)
	default:
		return "", fmt.Errorf("unsupported expression kind %q", expression.Kind)
	}
}

func renderSymbol(identity string, operands []string) (string, error) {
	binary := map[string]string{
		schemaexpr.Add: "+", schemaexpr.Subtract: "-", schemaexpr.Multiply: "*", schemaexpr.Divide: "/", schemaexpr.Remainder: "%", schemaexpr.Concat: "||",
		schemaexpr.Equal: "=", schemaexpr.NotEqual: "<>", schemaexpr.Less: "<", schemaexpr.LessEqual: "<=", schemaexpr.Greater: ">", schemaexpr.GreaterEq: ">=",
	}
	if operator, exists := binary[identity]; exists && len(operands) == 2 {
		return "(" + operands[0] + " " + operator + " " + operands[1] + ")", nil
	}
	switch identity {
	case schemaexpr.Lower:
		return unaryFunction("lower", operands)
	case schemaexpr.Upper:
		return unaryFunction("upper", operands)
	case schemaexpr.Length:
		return unaryFunction("length", operands)
	case schemaexpr.Coalesce:
		return "coalesce(" + strings.Join(operands, ", ") + ")", nil
	case schemaexpr.IsNull:
		return unarySuffix(" IS NULL", operands)
	case schemaexpr.IsNotNull:
		return unarySuffix(" IS NOT NULL", operands)
	case schemaexpr.In:
		if len(operands) < 2 {
			return "", fmt.Errorf("IN requires operands")
		}
		return "(" + operands[0] + " IN (" + strings.Join(operands[1:], ", ") + "))", nil
	case schemaexpr.CastInt16ToInt32, schemaexpr.CastInt16ToInt64, schemaexpr.CastInt32ToInt64:
		if len(operands) != 1 {
			return "", fmt.Errorf("integer cast requires one operand")
		}
		return "CAST(" + operands[0] + " AS INTEGER)", nil
	case schemaexpr.CastInt64ToString:
		if len(operands) != 1 {
			return "", fmt.Errorf("string cast requires one operand")
		}
		return "CAST(" + operands[0] + " AS TEXT)", nil
	case "sqlite.predicate.and":
		return "(" + strings.Join(operands, " AND ") + ")", nil
	case "sqlite.predicate.or":
		return "(" + strings.Join(operands, " OR ") + ")", nil
	case "sqlite.predicate.not":
		if len(operands) != 1 {
			return "", fmt.Errorf("NOT requires one operand")
		}
		return "(NOT " + operands[0] + ")", nil
	case "sqlite.check.bool-domain":
		if len(operands) != 1 {
			return "", fmt.Errorf("bool check arity")
		}
		return "(" + operands[0] + " IS NULL OR " + operands[0] + " IN (0, 1))", nil
	case "sqlite.check.integer-range":
		if len(operands) != 3 {
			return "", fmt.Errorf("range check arity")
		}
		return "(" + operands[0] + " IS NULL OR " + operands[0] + " BETWEEN " + operands[1] + " AND " + operands[2] + ")", nil
	case "sqlite.check.max-length":
		if len(operands) != 2 {
			return "", fmt.Errorf("length check arity")
		}
		return "(" + operands[0] + " IS NULL OR length(" + operands[0] + ") <= " + operands[1] + ")", nil
	case "sqlite.check.enum-membership":
		if len(operands) < 2 {
			return "", fmt.Errorf("enum check arity")
		}
		return "(" + operands[0] + " IS NULL OR " + operands[0] + " IN (" + strings.Join(operands[1:], ", ") + "))", nil
	case "sqlite.check.json-valid":
		if len(operands) != 1 {
			return "", fmt.Errorf("JSON check arity")
		}
		return "(" + operands[0] + " IS NULL OR json_valid(" + operands[0] + "))", nil
	case "sqlite.check.json-array":
		if len(operands) != 1 {
			return "", fmt.Errorf("JSON array check arity")
		}
		return "(" + operands[0] + " IS NULL OR (json_valid(" + operands[0] + ") AND json_type(" + operands[0] + ") = 'array'))", nil
	case "sqlite.check.uuid-canonical":
		if len(operands) != 1 {
			return "", fmt.Errorf("UUID check arity")
		}
		value := operands[0]
		return "(" + value + " IS NULL OR (length(" + value + ") = 36 AND lower(" + value + ") = " + value + " AND substr(" + value + ", 9, 1) = '-' AND substr(" + value + ", 14, 1) = '-' AND substr(" + value + ", 19, 1) = '-' AND substr(" + value + ", 24, 1) = '-' AND " + value + " NOT GLOB '*[^0-9a-f-]*'))", nil
	case "sqlite.check.date-canonical":
		if len(operands) != 1 {
			return "", fmt.Errorf("Date check arity")
		}
		value := operands[0]
		return "(" + value + " IS NULL OR (length(" + value + ") = 10 AND substr(" + value + ", 5, 1) = '-' AND substr(" + value + ", 8, 1) = '-' AND date(" + value + ") = " + value + "))", nil
	case "sqlite.check.time-canonical":
		if len(operands) != 2 {
			return "", fmt.Errorf("Time check arity")
		}
		precision, err := strconv.Atoi(operands[1])
		if err != nil || precision < 0 || precision > 6 {
			return "", fmt.Errorf("Time precision is invalid")
		}
		length := 8
		fraction := ""
		if precision > 0 {
			length += 1 + precision
			fraction = " AND substr(" + operands[0] + ", 9, 1) = '.' AND substr(" + operands[0] + ", 10, " + fmt.Sprint(precision) + ") NOT GLOB '*[^0-9]*'"
		}
		return fmt.Sprintf("(%s IS NULL OR (length(%s) = %d AND substr(%s, 1, 8) GLOB '[0-2][0-9]:[0-5][0-9]:[0-5][0-9]' AND CAST(substr(%s, 1, 2) AS INTEGER) <= 23%s))", operands[0], operands[0], length, operands[0], operands[0], fraction), nil
	case "sqlite.check.datetime-precision":
		if len(operands) != 2 {
			return "", fmt.Errorf("DateTime precision check arity")
		}
		return "(" + operands[0] + " IS NULL OR " + operands[0] + " % " + operands[1] + " = 0)", nil
	default:
		return "", fmt.Errorf("unregistered SQLite expression symbol %q", identity)
	}
}

func renderLiteral(literal ir.TypedLiteralIR) (string, error) {
	switch literal.Kind {
	case ir.LiteralBool:
		if literal.Canonical == "true" {
			return "1", nil
		}
		if literal.Canonical == "false" {
			return "0", nil
		}
	case ir.LiteralInteger, ir.LiteralFloat, ir.LiteralDecimal:
		if _, err := strconv.ParseFloat(literal.Canonical, 64); err == nil {
			return literal.Canonical, nil
		}
	case ir.LiteralString, ir.LiteralUUID, ir.LiteralDate, ir.LiteralTime, ir.LiteralDateTime, ir.LiteralJSON, ir.LiteralEnum, ir.LiteralList:
		return quoteLiteral(literal.Canonical), nil
	case ir.LiteralBytes:
		decoded, err := base64.RawStdEncoding.DecodeString(literal.Canonical)
		if err != nil {
			return "", fmt.Errorf("invalid canonical bytes literal: %w", err)
		}
		return "X'" + hex.EncodeToString(decoded) + "'", nil
	}
	return "", fmt.Errorf("unsupported canonical literal %s(%q)", literal.Kind, literal.Canonical)
}

func renderStorage(storage physical.StorageType) string {
	switch storage.Kind {
	case physical.StorageSQLiteInteger:
		return "INTEGER"
	case physical.StorageSQLiteReal:
		return "REAL"
	case physical.StorageSQLiteText:
		return "TEXT"
	case physical.StorageSQLiteBlob:
		return "BLOB"
	default:
		panic("validated SQLite storage kind is unreachable: " + storage.Kind)
	}
}

func renderFieldList(fields []ir.FieldID, columns map[ir.FieldID]physical.PhysicalColumn) (string, error) {
	values := make([]string, len(fields))
	for index, field := range fields {
		column, exists := columns[field]
		if !exists {
			return "", fmt.Errorf("sqlite render missing field=%s", field)
		}
		values[index] = physical.QuoteIdentifier(column.Name)
	}
	return strings.Join(values, ", "), nil
}

func renderAction(action ir.ReferentialAction) string {
	return map[ir.ReferentialAction]string{ir.ActionNoAction: "NO ACTION", ir.ActionRestrict: "RESTRICT", ir.ActionCascade: "CASCADE", ir.ActionSetNull: "SET NULL", ir.ActionSetDefault: "SET DEFAULT"}[action]
}

func renderDeferrability(value ir.Deferrability) string {
	switch value {
	case ir.InitiallyImmediate:
		return " DEFERRABLE INITIALLY IMMEDIATE"
	case ir.InitiallyDeferred:
		return " DEFERRABLE INITIALLY DEFERRED"
	default:
		return " NOT DEFERRABLE"
	}
}

func quoteLiteral(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
func unaryFunction(name string, values []string) (string, error) {
	if len(values) != 1 {
		return "", fmt.Errorf("%s requires one operand", name)
	}
	return name + "(" + values[0] + ")", nil
}
func unarySuffix(suffix string, values []string) (string, error) {
	if len(values) != 1 {
		return "", fmt.Errorf("suffix requires one operand")
	}
	return "(" + values[0] + suffix + ")", nil
}
