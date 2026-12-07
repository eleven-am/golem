package sqlite

import (
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	fulltextfolding "github.com/eleven-am/golem/go/internal/fulltext/folding"
	fulltextstorage "github.com/eleven-am/golem/go/internal/fulltext/storage"
	"github.com/eleven-am/golem/go/internal/physical"
	"golang.org/x/text/unicode/norm"
)

const (
	fullTextFoldFunction = "golem_fulltext_fold"
	fullTextNFCFunction  = "golem_fulltext_nfc"
)

func sqliteFullTextNFC(arguments []driver.Value) (driver.Value, error) {
	if len(arguments) != 1 {
		return nil, fmt.Errorf("%s: arity", fullTextNFCFunction)
	}
	if arguments[0] == nil {
		return nil, nil
	}
	value, ok := arguments[0].(string)
	if !ok {
		return nil, fmt.Errorf("%s: expected TEXT", fullTextNFCFunction)
	}
	for position := 0; position < len(value); position++ {
		if value[position] >= 0x80 {
			return norm.NFC.String(value), nil
		}
	}
	return value, nil
}

func sqliteFullTextField(value string, index fulltextcontract.Index) string {
	if index.Folding == fulltextcontract.FoldingDiacritics {
		return fullTextFoldFunction + "(" + value + ")"
	}
	if index.Normalization == fulltextcontract.NormalizationNFCLower {
		return fullTextNFCFunction + "(" + value + ")"
	}
	return value
}

func sqliteFullTextFold(arguments []driver.Value) (driver.Value, error) {
	if len(arguments) != 1 {
		return nil, fmt.Errorf("%s: arity", fullTextFoldFunction)
	}
	if arguments[0] == nil {
		return nil, nil
	}
	value, ok := arguments[0].(string)
	if !ok {
		return nil, fmt.Errorf("%s: expected TEXT", fullTextFoldFunction)
	}
	for position := 0; position < len(value); position++ {
		if value[position] >= 0x80 {
			return fulltextfolding.Diacritics(value), nil
		}
	}
	return value, nil
}

type sqliteFullTextObjects struct {
	keys, index physical.PhysicalName
	insert      physical.PhysicalName
	update      physical.PhysicalName
	delete      physical.PhysicalName
}

func sqliteFullTextNames(descriptor fulltextstorage.Descriptor) sqliteFullTextObjects {
	base := string(descriptor.Storage)
	return sqliteFullTextObjects{
		keys: physical.PhysicalName(base + "_keys"), index: physical.PhysicalName(base + "_fts"),
		insert: physical.PhysicalName(base + "_ai"), update: physical.PhysicalName(base + "_au"), delete: physical.PhysicalName(base + "_ad"),
	}
}

func renderFullTextExtension(extension physical.Extension, owner physical.PhysicalTable) ([]string, error) {
	descriptor, err := fulltextstorage.Decode(extension)
	if err != nil {
		return nil, fmt.Errorf("sqlite render full-text extension %s: %w", extension.ID, err)
	}
	columns := make(map[ir.FieldID]physical.PhysicalColumn, len(owner.Columns))
	for _, column := range owner.Columns {
		columns[column.ID] = column
	}
	if owner.PrimaryKey == nil || len(owner.PrimaryKey.Columns) == 0 {
		return nil, fmt.Errorf("sqlite render full-text extension %s: owner identity is absent", extension.ID)
	}
	identity := make([]physical.PhysicalColumn, len(owner.PrimaryKey.Columns))
	for position, field := range owner.PrimaryKey.Columns {
		column, exists := columns[field]
		if !exists || column.Nullable {
			return nil, fmt.Errorf("sqlite render full-text extension %s: owner identity is invalid", extension.ID)
		}
		identity[position] = column
	}
	fields := make([]physical.PhysicalColumn, len(descriptor.Index.Fields))
	for position, field := range descriptor.Index.Fields {
		column, exists := columns[ir.FieldID(field.ID)]
		if !exists {
			return nil, fmt.Errorf("sqlite render full-text extension %s: field %s is absent", extension.ID, field.ID)
		}
		fields[position] = column
	}
	names := sqliteFullTextNames(descriptor)
	keyNames := make([]string, len(identity))
	identityMatchOld := make([]string, len(identity))
	identityMatchNew := make([]string, len(identity))
	for position, column := range identity {
		keyNames[position] = physical.QuoteIdentifier(column.Name)
		identityMatchOld[position] = physical.QuoteIdentifier(column.Name) + "=OLD." + physical.QuoteIdentifier(column.Name)
		identityMatchNew[position] = physical.QuoteIdentifier(column.Name) + "=NEW." + physical.QuoteIdentifier(column.Name)
	}
	shadowColumns := append([]physical.PhysicalColumn(nil), identity...)
	shadowSeen := make(map[ir.FieldID]bool, len(identity))
	for _, column := range identity {
		shadowSeen[column.ID] = true
	}
	for _, key := range owner.Uniques {
		for _, field := range key.Columns {
			if !shadowSeen[field] {
				shadowSeen[field] = true
				shadowColumns = append(shadowColumns, columns[field])
			}
		}
	}
	shadowDefinitions := make([]string, len(shadowColumns))
	shadowNames := make([]string, len(shadowColumns))
	newShadow := make([]string, len(shadowColumns))
	for position, column := range shadowColumns {
		nullability := " NOT NULL"
		if column.Nullable {
			nullability = ""
		}
		shadowDefinitions[position] = physical.QuoteIdentifier(column.Name) + " " + renderStorage(column.Storage) + nullability
		shadowNames[position] = physical.QuoteIdentifier(column.Name)
		newShadow[position] = "NEW." + physical.QuoteIdentifier(column.Name)
	}
	shadowDefinitions = append(shadowDefinitions, physical.QuoteIdentifier(fulltextstorage.SQLiteOwnerRowIDColumn)+" INTEGER NOT NULL")
	shadowNames = append(shadowNames, physical.QuoteIdentifier(fulltextstorage.SQLiteOwnerRowIDColumn))
	newShadow = append(newShadow, "NEW.rowid")
	uniqueDefinitions := make([]string, len(owner.Uniques))
	for position, key := range owner.Uniques {
		names := make([]string, len(key.Columns))
		for columnPosition, field := range key.Columns {
			names[columnPosition] = physical.QuoteIdentifier(columns[field].Name)
		}
		uniqueDefinitions[position] = "UNIQUE (" + strings.Join(names, ", ") + ")"
	}
	fieldNames := make([]string, len(fields))
	newFields := make([]string, len(fields))
	for position, column := range fields {
		fieldNames[position] = physical.QuoteIdentifier(sqliteFullTextFieldName(position))
		newFields[position] = sqliteFullTextField("COALESCE(NEW."+physical.QuoteIdentifier(column.Name)+",'')", descriptor.Index)
	}
	tokenizer := "unicode61 remove_diacritics 0"
	options := []string{"content=''", "contentless_delete=1", "tokenize=" + quoteLiteral(tokenizer)}
	if len(descriptor.Index.Prefix) != 0 {
		parts := make([]string, len(descriptor.Index.Prefix))
		for position, length := range descriptor.Index.Prefix {
			parts[position] = strconv.Itoa(int(length))
		}
		options = append(options, "prefix="+quoteLiteral(strings.Join(parts, " ")))
	}
	docidOld := "(SELECT " + physical.QuoteIdentifier("docid") + " FROM " + physical.QuoteIdentifier(names.keys) + " WHERE " + strings.Join(identityMatchOld, " AND ") + ")"
	docidNew := "(SELECT " + physical.QuoteIdentifier("docid") + " FROM " + physical.QuoteIdentifier(names.keys) + " WHERE " + strings.Join(identityMatchNew, " AND ") + ")"
	allKeys := append([]physical.PhysicalKey{*owner.PrimaryKey}, owner.Uniques...)
	conflicts := make([]string, len(allKeys))
	for keyPosition, key := range allKeys {
		parts := make([]string, len(key.Columns))
		for position, field := range key.Columns {
			column := columns[field]
			parts[position] = physical.QuoteIdentifier(column.Name) + "=NEW." + physical.QuoteIdentifier(column.Name)
		}
		conflicts[keyPosition] = "(" + strings.Join(parts, " AND ") + ")"
	}
	conflictBase := "(" + strings.Join(conflicts, " OR ") + ")"
	conflictBase = "(" + conflictBase + " OR " + physical.QuoteIdentifier(fulltextstorage.SQLiteOwnerRowIDColumn) + "=NEW.rowid)"
	cleanupConflicts := func(excluded []string) string {
		predicate := conflictBase + " AND NOT (" + strings.Join(excluded, " AND ") + ")"
		docids := "SELECT " + physical.QuoteIdentifier("docid") + " FROM " + physical.QuoteIdentifier(names.keys) + " WHERE " + predicate
		return "DELETE FROM " + physical.QuoteIdentifier(names.index) + " WHERE rowid IN (" + docids + "); DELETE FROM " + physical.QuoteIdentifier(names.keys) + " WHERE " + predicate
	}
	insertCleanup := cleanupConflicts(identityMatchNew)
	updateCleanup := cleanupConflicts(identityMatchOld)
	insertIndex := "INSERT INTO " + physical.QuoteIdentifier(names.index) + " (rowid," + strings.Join(fieldNames, ",") + ") VALUES (" + docidNew + "," + strings.Join(newFields, ",") + ")"
	updateFields, err := fulltextstorage.UpdateColumns(extension, owner)
	if err != nil {
		return nil, err
	}
	updateColumns := make([]string, len(updateFields))
	for position, column := range updateFields {
		updateColumns[position] = physical.QuoteIdentifier(column.Name)
	}
	updateColumns = append(updateColumns, physical.QuoteIdentifier("rowid"))
	keyConstraints := append([]string{"UNIQUE (" + strings.Join(keyNames, ", ") + ")", "UNIQUE (" + physical.QuoteIdentifier(fulltextstorage.SQLiteOwnerRowIDColumn) + ")"}, uniqueDefinitions...)
	refreshShadow := "UPDATE " + physical.QuoteIdentifier(names.keys) + " SET (" + strings.Join(shadowNames, ",") + ")=(" + strings.Join(newShadow, ",") + ") WHERE " + strings.Join(identityMatchNew, " AND ")
	return []string{
		"CREATE TABLE " + physical.QuoteIdentifier(names.keys) + " (" + physical.QuoteIdentifier("docid") + " INTEGER PRIMARY KEY, " + strings.Join(shadowDefinitions, ", ") + ", " + strings.Join(keyConstraints, ", ") + ") STRICT",
		"CREATE VIRTUAL TABLE " + physical.QuoteIdentifier(names.index) + " USING fts5(" + strings.Join(fieldNames, ",") + "," + strings.Join(options, ",") + ")",
		"CREATE TRIGGER " + physical.QuoteIdentifier(names.insert) + " AFTER INSERT ON " + physical.QuoteIdentifier(owner.Name) + " BEGIN " + insertCleanup + "; DELETE FROM " + physical.QuoteIdentifier(names.index) + " WHERE rowid=" + docidNew + "; " + refreshShadow + "; INSERT OR IGNORE INTO " + physical.QuoteIdentifier(names.keys) + " (" + strings.Join(shadowNames, ",") + ") VALUES (" + strings.Join(newShadow, ",") + "); " + insertIndex + "; END",
		"CREATE TRIGGER " + physical.QuoteIdentifier(names.update) + " AFTER UPDATE OF " + strings.Join(updateColumns, ",") + " ON " + physical.QuoteIdentifier(owner.Name) + " BEGIN " + updateCleanup + "; DELETE FROM " + physical.QuoteIdentifier(names.index) + " WHERE rowid=" + docidOld + "; UPDATE " + physical.QuoteIdentifier(names.keys) + " SET (" + strings.Join(shadowNames, ",") + ")=(" + strings.Join(newShadow, ",") + ") WHERE " + strings.Join(identityMatchOld, " AND ") + "; " + insertIndex + "; END",
		"CREATE TRIGGER " + physical.QuoteIdentifier(names.delete) + " AFTER DELETE ON " + physical.QuoteIdentifier(owner.Name) + " BEGIN DELETE FROM " + physical.QuoteIdentifier(names.index) + " WHERE rowid=" + docidOld + "; DELETE FROM " + physical.QuoteIdentifier(names.keys) + " WHERE " + strings.Join(identityMatchOld, " AND ") + "; END",
	}, nil
}

func renderFullTextBackfill(extension physical.Extension, owner physical.PhysicalTable) ([]string, error) {
	descriptor, err := fulltextstorage.Decode(extension)
	if err != nil {
		return nil, err
	}
	columns := make(map[ir.FieldID]physical.PhysicalColumn, len(owner.Columns))
	for _, column := range owner.Columns {
		columns[column.ID] = column
	}
	names := sqliteFullTextNames(descriptor)
	shadowFields := append([]ir.FieldID(nil), owner.PrimaryKey.Columns...)
	shadowSeen := make(map[ir.FieldID]bool, len(shadowFields))
	for _, field := range shadowFields {
		shadowSeen[field] = true
	}
	for _, key := range owner.Uniques {
		for _, field := range key.Columns {
			if !shadowSeen[field] {
				shadowSeen[field] = true
				shadowFields = append(shadowFields, field)
			}
		}
	}
	identityNames := make([]string, len(shadowFields))
	identitySelect := make([]string, len(shadowFields))
	identityJoin := make([]string, len(owner.PrimaryKey.Columns))
	for position, field := range shadowFields {
		column := columns[field]
		identityNames[position] = physical.QuoteIdentifier(column.Name)
		identitySelect[position] = "o." + physical.QuoteIdentifier(column.Name)
		if position < len(owner.PrimaryKey.Columns) {
			identityJoin[position] = "k." + physical.QuoteIdentifier(column.Name) + "=o." + physical.QuoteIdentifier(column.Name)
		}
	}
	identityNames = append(identityNames, physical.QuoteIdentifier(fulltextstorage.SQLiteOwnerRowIDColumn))
	identitySelect = append(identitySelect, "o.rowid")
	fieldNames := make([]string, len(descriptor.Index.Fields))
	fieldSelect := make([]string, len(descriptor.Index.Fields))
	for position, field := range descriptor.Index.Fields {
		column := columns[ir.FieldID(field.ID)]
		fieldNames[position] = physical.QuoteIdentifier(sqliteFullTextFieldName(position))
		fieldSelect[position] = sqliteFullTextField("COALESCE(o."+physical.QuoteIdentifier(column.Name)+",'')", descriptor.Index)
	}
	return []string{
		"INSERT INTO " + physical.QuoteIdentifier(names.keys) + " (" + strings.Join(identityNames, ",") + ") SELECT " + strings.Join(identitySelect, ",") + " FROM " + physical.QuoteIdentifier(owner.Name) + " AS o",
		"INSERT INTO " + physical.QuoteIdentifier(names.index) + " (rowid," + strings.Join(fieldNames, ",") + ") SELECT k." + physical.QuoteIdentifier("docid") + "," + strings.Join(fieldSelect, ",") + " FROM " + physical.QuoteIdentifier(owner.Name) + " AS o JOIN " + physical.QuoteIdentifier(names.keys) + " AS k ON " + strings.Join(identityJoin, " AND "),
	}, nil
}

func sqliteFullTextFieldName(position int) physical.PhysicalName {
	return physical.PhysicalName("_golem_field_" + strconv.Itoa(position))
}

func dropFullTextExtension(extension physical.Extension) ([]string, error) {
	descriptor, err := fulltextstorage.Decode(extension)
	if err != nil {
		return nil, err
	}
	names := sqliteFullTextNames(descriptor)
	return []string{
		"DROP TRIGGER " + physical.QuoteIdentifier(names.insert),
		"DROP TRIGGER " + physical.QuoteIdentifier(names.update),
		"DROP TRIGGER " + physical.QuoteIdentifier(names.delete),
		"DROP TABLE " + physical.QuoteIdentifier(names.index),
		"DROP TABLE " + physical.QuoteIdentifier(names.keys),
	}, nil
}
