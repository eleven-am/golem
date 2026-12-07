package postgresql

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	fulltextpostgresql "github.com/eleven-am/golem/go/internal/fulltext/postgresql"
	fulltextstorage "github.com/eleven-am/golem/go/internal/fulltext/storage"
	"github.com/eleven-am/golem/go/internal/physical"
)

type postgresqlFullTextObjects struct {
	table, document physical.PhysicalName
	function        physical.PhysicalName
	insert          physical.PhysicalName
	update          physical.PhysicalName
	delete          physical.PhysicalName
	truncate        physical.PhysicalName
}

func postgresqlFullTextNames(descriptor fulltextstorage.Descriptor) postgresqlFullTextObjects {
	base := string(descriptor.Storage)
	return postgresqlFullTextObjects{
		table: physical.PhysicalName(base + "_fts"), document: physical.PhysicalName(base + "_fts_document"),
		function: physical.PhysicalName(base + "_sync"), insert: physical.PhysicalName(base + "_ai"),
		update: physical.PhysicalName(base + "_au"), delete: physical.PhysicalName(base + "_ad"), truncate: physical.PhysicalName(base + "_at"),
	}
}

func renderPostgreSQLFullTextExtension(namespace physical.PhysicalName, extension physical.Extension, owner physical.PhysicalTable) ([]string, error) {
	descriptor, err := fulltextstorage.Decode(extension)
	if err != nil {
		return nil, fmt.Errorf("postgresql render full-text extension %s: %w", extension.ID, err)
	}
	columns := make(map[ir.FieldID]physical.PhysicalColumn, len(owner.Columns))
	for _, column := range owner.Columns {
		columns[column.ID] = column
	}
	if owner.PrimaryKey == nil || len(owner.PrimaryKey.Columns) == 0 {
		return nil, fmt.Errorf("postgresql render full-text extension %s: owner identity is absent", extension.ID)
	}
	identity := make([]physical.PhysicalColumn, len(owner.PrimaryKey.Columns))
	for position, field := range owner.PrimaryKey.Columns {
		column, exists := columns[field]
		if !exists || column.Nullable {
			return nil, fmt.Errorf("postgresql render full-text extension %s: owner identity is invalid", extension.ID)
		}
		identity[position] = column
	}
	fields := make([]physical.PhysicalColumn, len(descriptor.Index.Fields))
	for position, field := range descriptor.Index.Fields {
		column, exists := columns[ir.FieldID(field.ID)]
		if !exists {
			return nil, fmt.Errorf("postgresql render full-text extension %s: field %s is absent", extension.ID, field.ID)
		}
		fields[position] = column
	}
	classes, err := postgresqlFullTextClasses(descriptor.Index)
	if err != nil {
		return nil, err
	}
	names := postgresqlFullTextNames(descriptor)
	identityDefinitions := make([]string, len(identity))
	identityNames := make([]string, len(identity))
	newIdentity := make([]string, len(identity))
	oldMatch := make([]string, len(identity))
	for position, column := range identity {
		storage, storageErr := renderStorage(column.Storage)
		if storageErr != nil {
			return nil, storageErr
		}
		identityDefinitions[position] = physical.QuoteIdentifier(column.Name) + " " + storage + " NOT NULL"
		identityNames[position] = physical.QuoteIdentifier(column.Name)
		newIdentity[position] = "NEW." + physical.QuoteIdentifier(column.Name)
		oldMatch[position] = physical.QuoteIdentifier(column.Name) + "=OLD." + physical.QuoteIdentifier(column.Name)
	}
	vectors := make([]string, len(fields))
	for position, column := range fields {
		vectors[position] = postgresqlFullTextVector("NEW."+physical.QuoteIdentifier(column.Name), descriptor.Index, classes[position])
	}
	updateFields, err := fulltextstorage.UpdateColumns(extension, owner)
	if err != nil {
		return nil, err
	}
	updateColumns := make([]string, len(updateFields))
	for position, column := range updateFields {
		updateColumns[position] = physical.QuoteIdentifier(column.Name)
	}
	deleteOld := "DELETE FROM " + physical.QualifiedIdentifier(namespace, names.table) + " WHERE " + strings.Join(oldMatch, " AND ")
	insertNew := "INSERT INTO " + physical.QualifiedIdentifier(namespace, names.table) + " (" + strings.Join(identityNames, ",") + "," + physical.QuoteIdentifier("document") + ") VALUES (" + strings.Join(newIdentity, ",") + "," + postgresqlFullTextDocument(vectors) + ")"
	clear := "DELETE FROM " + physical.QualifiedIdentifier(namespace, names.table)
	body := "BEGIN IF TG_OP='TRUNCATE' THEN " + clear + "; RETURN NULL; END IF; IF TG_OP='DELETE' THEN " + deleteOld + "; RETURN OLD; END IF; IF TG_OP='UPDATE' THEN " + deleteOld + "; END IF; " + insertNew + "; RETURN NEW; END"
	return []string{
		"CREATE TABLE " + physical.QualifiedIdentifier(namespace, names.table) + " (" + strings.Join(identityDefinitions, ", ") + ", " + physical.QuoteIdentifier("document") + " tsvector NOT NULL, PRIMARY KEY (" + strings.Join(identityNames, ", ") + "))",
		"CREATE INDEX " + physical.QuoteIdentifier(names.document) + " ON " + physical.QualifiedIdentifier(namespace, names.table) + " USING gin (" + physical.QuoteIdentifier("document") + ")",
		"CREATE FUNCTION " + physical.QualifiedIdentifier(namespace, names.function) + "() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog AS " + quoteDollar(body),
		"CREATE TRIGGER " + physical.QuoteIdentifier(names.insert) + " AFTER INSERT ON " + physical.QualifiedIdentifier(namespace, owner.Name) + " FOR EACH ROW EXECUTE FUNCTION " + physical.QualifiedIdentifier(namespace, names.function) + "()",
		"CREATE TRIGGER " + physical.QuoteIdentifier(names.update) + " AFTER UPDATE OF " + strings.Join(updateColumns, ",") + " ON " + physical.QualifiedIdentifier(namespace, owner.Name) + " FOR EACH ROW EXECUTE FUNCTION " + physical.QualifiedIdentifier(namespace, names.function) + "()",
		"CREATE TRIGGER " + physical.QuoteIdentifier(names.delete) + " AFTER DELETE ON " + physical.QualifiedIdentifier(namespace, owner.Name) + " FOR EACH ROW EXECUTE FUNCTION " + physical.QualifiedIdentifier(namespace, names.function) + "()",
		"CREATE TRIGGER " + physical.QuoteIdentifier(names.truncate) + " AFTER TRUNCATE ON " + physical.QualifiedIdentifier(namespace, owner.Name) + " FOR EACH STATEMENT EXECUTE FUNCTION " + physical.QualifiedIdentifier(namespace, names.function) + "()",
		"REVOKE ALL ON FUNCTION " + physical.QualifiedIdentifier(namespace, names.function) + "() FROM PUBLIC",
	}, nil
}

func renderPostgreSQLFullTextBackfill(namespace physical.PhysicalName, extension physical.Extension, owner physical.PhysicalTable) ([]string, error) {
	descriptor, err := fulltextstorage.Decode(extension)
	if err != nil {
		return nil, err
	}
	columns := make(map[ir.FieldID]physical.PhysicalColumn, len(owner.Columns))
	for _, column := range owner.Columns {
		columns[column.ID] = column
	}
	classes, err := postgresqlFullTextClasses(descriptor.Index)
	if err != nil {
		return nil, err
	}
	identityNames := make([]string, len(owner.PrimaryKey.Columns))
	identitySelect := make([]string, len(owner.PrimaryKey.Columns))
	for position, field := range owner.PrimaryKey.Columns {
		column := columns[field]
		identityNames[position] = physical.QuoteIdentifier(column.Name)
		identitySelect[position] = "o." + physical.QuoteIdentifier(column.Name)
	}
	vectors := make([]string, len(descriptor.Index.Fields))
	for position, field := range descriptor.Index.Fields {
		column := columns[ir.FieldID(field.ID)]
		vectors[position] = postgresqlFullTextVector("o."+physical.QuoteIdentifier(column.Name), descriptor.Index, classes[position])
	}
	names := postgresqlFullTextNames(descriptor)
	return []string{"INSERT INTO " + physical.QualifiedIdentifier(namespace, names.table) + " (" + strings.Join(identityNames, ",") + "," + physical.QuoteIdentifier("document") + ") SELECT " + strings.Join(identitySelect, ",") + "," + postgresqlFullTextDocument(vectors) + " FROM " + physical.QualifiedIdentifier(namespace, owner.Name) + " AS o"}, nil
}

func postgresqlFullTextDocument(vectors []string) string {
	const boundary = "'''_golem.fulltext.field.boundary_'':1'::pg_catalog.tsvector"
	return strings.Join(vectors, " || "+boundary+" || ")
}

func postgresqlFullTextVector(value string, index fulltextcontract.Index, class byte) string {
	return "setweight(to_tsvector('simple'," + fulltextpostgresql.NormalizeTextFor(value, index.Folding, index.Normalization) + "),'" + string(class) + "')"
}

func renderPostgreSQLFullTextPrerequisite() string {
	guard := "BEGIN IF current_setting('server_encoding')<>'UTF8' THEN RAISE EXCEPTION 'golem full-text search requires UTF8 server encoding'; END IF; IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_collation c JOIN pg_catalog.pg_namespace n ON n.oid=c.collnamespace WHERE n.nspname='pg_catalog' AND c.collname='und-x-icu' AND c.collprovider='i' AND c.collisdeterministic AND c.collencoding IN (-1,pg_catalog.pg_char_to_encoding('UTF8'))) THEN RAISE EXCEPTION 'golem full-text search requires deterministic ICU collation pg_catalog.und-x-icu'; END IF; END"
	return "DO " + quoteDollar(guard)
}

func dropPostgreSQLFullTextExtension(namespace physical.PhysicalName, extension physical.Extension, owner physical.PhysicalTable) ([]string, error) {
	descriptor, err := fulltextstorage.Decode(extension)
	if err != nil {
		return nil, err
	}
	names := postgresqlFullTextNames(descriptor)
	return []string{
		"DROP TRIGGER " + physical.QuoteIdentifier(names.insert) + " ON " + physical.QualifiedIdentifier(namespace, owner.Name),
		"DROP TRIGGER " + physical.QuoteIdentifier(names.update) + " ON " + physical.QualifiedIdentifier(namespace, owner.Name),
		"DROP TRIGGER " + physical.QuoteIdentifier(names.delete) + " ON " + physical.QualifiedIdentifier(namespace, owner.Name),
		"DROP TRIGGER " + physical.QuoteIdentifier(names.truncate) + " ON " + physical.QualifiedIdentifier(namespace, owner.Name),
		"DROP FUNCTION " + physical.QualifiedIdentifier(namespace, names.function) + "()",
		"DROP TABLE " + physical.QualifiedIdentifier(namespace, names.table),
	}, nil
}

func postgresqlFullTextClasses(index fulltextcontract.Index) ([]byte, error) {
	weights := make([]float64, 0, len(index.Fields))
	seen := make(map[float64]bool)
	for _, field := range index.Fields {
		if !seen[field.Weight] {
			seen[field.Weight] = true
			weights = append(weights, field.Weight)
		}
	}
	if len(weights) > 4 {
		return nil, fmt.Errorf("postgresql full-text index supports at most four distinct weights")
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(weights)))
	classes := make(map[float64]byte, len(weights))
	for position, weight := range weights {
		classes[weight] = byte('A' + position)
	}
	result := make([]byte, len(index.Fields))
	for position, field := range index.Fields {
		result[position] = classes[field.Weight]
	}
	return result, nil
}

func quoteDollar(value string) string { return "$golem$" + value + "$golem$" }
