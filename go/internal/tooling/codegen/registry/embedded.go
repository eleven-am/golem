package registry

import (
	"bytes"
	"fmt"
	"path/filepath"
)

// DataFile is a canonical schema document embedded by the generated registry.
type DataFile struct {
	Path    string
	Content []byte
}

type embeddedSchemaFiles struct {
	source    *bytes.Buffer
	directory string
	files     []DataFile
}

func (output *embeddedSchemaFiles) add(name string, payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	filename := "zz_golem_schema_" + name
	variable := fmt.Sprintf("golemGeneratedSchemaData%d", len(output.files))
	output.files = append(output.files, DataFile{Path: filepath.Join(output.directory, filename), Content: payload})
	fmt.Fprintf(output.source, "\n//go:embed %s\nvar %s []byte\n", filename, variable)
	return variable
}

func emitEmbeddedBundle(source *bytes.Buffer, request Request, golem, syncAlias string, bundle *preparedBundle) []DataFile {
	output := embeddedSchemaFiles{source: source, directory: request.AppPackage.Directory}
	model := output.add("model.json", bundle.model.payload)
	contract := output.add("contract.json", bundle.contract.payload)
	type embeddedProvider struct {
		preparedProvider
		schema, manifest, reviewedModel string
	}
	providers := make([]embeddedProvider, 0, len(bundle.providers))
	for _, provider := range bundle.providers {
		name := string(provider.provider)
		providers = append(providers, embeddedProvider{
			preparedProvider: provider,
			schema:           output.add(name+".bin", provider.document.payload),
			manifest:         output.add(name+"_migration.json", provider.migrationManifest),
			reviewedModel:    output.add(name+"_reviewed_model.json", provider.migrationModel),
		})
	}
	fmt.Fprintf(source, "\nvar golemGeneratedBundle = %s.OnceValue(func() %s.SchemaBundle {\n", syncAlias, golem)
	fmt.Fprintf(source, "\treturn %s.GeneratedSchemaBundle(\n", golem)
	source.WriteString("\t\tgolemGeneratedGenerationDigest(),\n")
	fmt.Fprintf(source, "\t\t%q,\n\t\t%q,\n", request.GeneratorVersion, request.TemplateABIVersion)
	fmt.Fprintf(source, "\t\t%s,\n", documentLiteral(golem, bundle.model, model))
	fmt.Fprintf(source, "\t\t%s,\n", documentLiteral(golem, bundle.contract, contract))
	for _, provider := range providers {
		if len(provider.migrationManifest) == 0 {
			fmt.Fprintf(source, "\t\t%s.GeneratedProviderSchemaDocument(%s, %s, %s),\n", golem, providerLiteral(golem, provider.provider), digestLiteral(golem, provider.systemFingerprint), documentLiteral(golem, provider.document, provider.schema))
		} else if len(provider.migrationModel) != 0 {
			fmt.Fprintf(source, "\t\t%s.GeneratedProviderSchemaDocumentWithMigration(%s, %s, %s, %s.GeneratedMigrationManifestDocumentWithModel(golemGeneratedGenerationDigest(), %s, %s, %s)),\n", golem, providerLiteral(golem, provider.provider), digestLiteral(golem, provider.systemFingerprint), documentLiteral(golem, provider.document, provider.schema), golem, providerLiteral(golem, provider.provider), provider.manifest, provider.reviewedModel)
		} else {
			fmt.Fprintf(source, "\t\t%s.GeneratedProviderSchemaDocumentWithMigration(%s, %s, %s, %s.GeneratedMigrationManifestDocument(golemGeneratedGenerationDigest(), %s, %s)),\n", golem, providerLiteral(golem, provider.provider), digestLiteral(golem, provider.systemFingerprint), documentLiteral(golem, provider.document, provider.schema), golem, providerLiteral(golem, provider.provider), provider.manifest)
		}
	}
	source.WriteString("\t)\n})\n")
	return output.files
}

func documentLiteral(golem string, document preparedDocument, payload string) string {
	return fmt.Sprintf("%s.GeneratedSchemaDocument(%d, %d, %s, %s)", golem, document.formatVersion, document.canonicalVersion, digestLiteral(golem, document.fingerprint), payload)
}
