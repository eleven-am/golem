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

func emitEmbeddedBundle(source *bytes.Buffer, request Request, golem, syncAlias string, bundle *preparedBundle) []DataFile {
	var files []DataFile
	embed := func(name string, payload []byte) string {
		if len(payload) == 0 {
			return ""
		}
		filename := "zz_golem_schema_" + name
		variable := fmt.Sprintf("golemGeneratedSchemaData%d", len(files))
		files = append(files, DataFile{Path: filepath.Join(request.AppPackage.Directory, filename), Content: payload})
		fmt.Fprintf(source, "\n//go:embed %s\nvar %s []byte\n", filename, variable)
		return variable
	}
	model := embed("model.json", bundle.model.payload)
	contract := embed("contract.json", bundle.contract.payload)
	type embeddedProvider struct {
		preparedProvider
		schema, manifest, reviewedModel string
	}
	providers := make([]embeddedProvider, 0, len(bundle.providers))
	for _, provider := range bundle.providers {
		name := string(provider.provider)
		providers = append(providers, embeddedProvider{
			preparedProvider: provider,
			schema:           embed(name+".bin", provider.document.payload),
			manifest:         embed(name+"_migration.json", provider.migrationManifest),
			reviewedModel:    embed(name+"_reviewed_model.json", provider.migrationModel),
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
	return files
}

func documentLiteral(golem string, document preparedDocument, payload string) string {
	return fmt.Sprintf("%s.GeneratedSchemaDocument(%d, %d, %s, %s)", golem, document.formatVersion, document.canonicalVersion, digestLiteral(golem, document.fingerprint), payload)
}
