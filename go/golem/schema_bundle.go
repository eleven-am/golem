package golem

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
)

// SchemaBundleFormatVersion versions the public, representation-opaque schema
// bundle ABI emitted into the application package.
const SchemaBundleFormatVersion uint16 = 2

// SchemaDigest is a fixed-width SHA-256 digest. Generated code uses array
// literals so malformed or non-canonical textual fingerprints cannot enter the
// runtime registry.
type SchemaDigest [32]byte

// String returns the digest as lowercase hexadecimal.
func (digest SchemaDigest) String() string { return hex.EncodeToString(digest[:]) }

// GenerationDigestError reports a mixed, missing, or invalid package
// generation during explicit application-registry composition.
type GenerationDigestError struct {
	Registry     string
	PackageIndex int
	Expected     SchemaDigest
	Actual       SchemaDigest
}

// Error describes the unstamped or mismatched generation digest.
func (err *GenerationDigestError) Error() string {
	if err.PackageIndex < 0 {
		return fmt.Sprintf("generated %s registry has an unstamped expected generation digest", err.Registry)
	}
	return fmt.Sprintf("generated %s package %d has generation digest %s; want %s", err.Registry, err.PackageIndex, err.Actual, err.Expected)
}

func validateGenerationDigests(registry string, expected SchemaDigest, actual []SchemaDigest) error {
	if expected == (SchemaDigest{}) {
		return &GenerationDigestError{Registry: registry, PackageIndex: -1}
	}
	for index, digest := range actual {
		if digest != expected {
			return &GenerationDigestError{Registry: registry, PackageIndex: index, Expected: expected, Actual: digest}
		}
	}
	return nil
}

// SchemaDocument is one immutable canonical schema blob and its exact format
// and fingerprint identity. Its representation is intentionally opaque: a
// future internal runtime consumer owns decoding and validation semantics.
type SchemaDocument struct {
	formatVersion    uint32
	canonicalVersion uint32
	fingerprint      SchemaDigest
	payload          []byte
}

// GeneratedSchemaDocument builds a schema document from its format version,
// canonical version, fingerprint, and a copy of payload. It is called by
// generated code; applications do not call it directly.
func GeneratedSchemaDocument(formatVersion, canonicalVersion uint32, fingerprint SchemaDigest, payload []byte) SchemaDocument {
	return SchemaDocument{formatVersion: formatVersion, canonicalVersion: canonicalVersion, fingerprint: fingerprint, payload: append([]byte(nil), payload...)}
}

// FormatVersion returns the document's format version.
func (document SchemaDocument) FormatVersion() uint32 { return document.formatVersion }

// CanonicalVersion returns the version of the document's canonical encoding.
func (document SchemaDocument) CanonicalVersion() uint32 { return document.canonicalVersion }

// Fingerprint returns the document's fingerprint.
func (document SchemaDocument) Fingerprint() SchemaDigest { return document.fingerprint }

// Bytes returns a copy of the document's canonical bytes.
func (document SchemaDocument) Bytes() []byte { return append([]byte(nil), document.payload...) }

func (document SchemaDocument) clone() SchemaDocument {
	return GeneratedSchemaDocument(document.formatVersion, document.canonicalVersion, document.fingerprint, document.payload)
}

// ProviderSchemaDocument associates a canonical PhysicalSchema blob with its
// declared provider. Physical identifiers exist only inside SchemaDocument's
// opaque byte payload.
type ProviderSchemaDocument struct {
	provider          Provider
	systemFingerprint SchemaDigest
	schema            SchemaDocument
	migration         MigrationManifestDocument
	hasMigration      bool
}

// GeneratedProviderSchemaDocument builds a provider schema document without a
// reviewed migration manifest. It is called by generated code; applications do
// not call it directly.
func GeneratedProviderSchemaDocument(provider Provider, systemFingerprint SchemaDigest, schema SchemaDocument) ProviderSchemaDocument {
	return ProviderSchemaDocument{provider: provider, systemFingerprint: systemFingerprint, schema: schema.clone()}
}

// GeneratedProviderSchemaDocumentWithMigration is the generated-code-only
// composition point for one provider schema and its exact reviewed migration
// history. Applications receive the resulting opaque value; migration
// implementation types never cross the public package boundary.
func GeneratedProviderSchemaDocumentWithMigration(provider Provider, systemFingerprint SchemaDigest, schema SchemaDocument, migration MigrationManifestDocument) ProviderSchemaDocument {
	return ProviderSchemaDocument{provider: provider, systemFingerprint: systemFingerprint, schema: schema.clone(), migration: migration.clone(), hasMigration: true}
}

// Provider returns the database provider the document describes.
func (document ProviderSchemaDocument) Provider() Provider { return document.provider }

// SystemFingerprint returns the provider's system schema fingerprint.
func (document ProviderSchemaDocument) SystemFingerprint() SchemaDigest {
	return document.systemFingerprint
}

// Schema returns a copy of the provider's physical schema document.
func (document ProviderSchemaDocument) Schema() SchemaDocument { return document.schema.clone() }
func (document ProviderSchemaDocument) clone() ProviderSchemaDocument {
	if document.hasMigration {
		return GeneratedProviderSchemaDocumentWithMigration(document.provider, document.systemFingerprint, document.schema, document.migration)
	}
	return GeneratedProviderSchemaDocument(document.provider, document.systemFingerprint, document.schema)
}

// MigrationManifestDocument is an immutable, representation-opaque reviewed
// migration manifest embedded into generated applications. Its binding digest
// prevents a manifest from another generation or provider being substituted
// without detection during runtime preflight.
type MigrationManifestDocument struct {
	formatVersion    uint16
	generationDigest SchemaDigest
	provider         Provider
	bindingDigest    SchemaDigest
	payload          []byte
	reviewedModel    []byte
}

const migrationManifestDocumentFormatVersion uint16 = 1
const migrationManifestModelDocumentFormatVersion uint16 = 2

// GeneratedMigrationManifestDocument builds a reviewed migration manifest bound
// to generationDigest and provider. It is called by generated code;
// applications do not call it directly.
func GeneratedMigrationManifestDocument(generationDigest SchemaDigest, provider Provider, payload []byte) MigrationManifestDocument {
	return MigrationManifestDocument{
		formatVersion: migrationManifestDocumentFormatVersion, generationDigest: generationDigest,
		provider: provider, bindingDigest: migrationManifestBinding(generationDigest, provider, payload),
		payload: append([]byte(nil), payload...),
	}
}

// GeneratedMigrationManifestDocumentWithModel builds a reviewed migration
// manifest that also binds the reviewed migration model bytes.
// It is called by generated code; applications do not call it directly.
func GeneratedMigrationManifestDocumentWithModel(generationDigest SchemaDigest, provider Provider, payload, reviewedModel []byte) MigrationManifestDocument {
	document := GeneratedMigrationManifestDocument(generationDigest, provider, payload)
	document.formatVersion = migrationManifestModelDocumentFormatVersion
	document.reviewedModel = append([]byte(nil), reviewedModel...)
	document.bindingDigest = migrationManifestModelBinding(generationDigest, provider, payload, reviewedModel)
	return document
}

func (document MigrationManifestDocument) clone() MigrationManifestDocument {
	return MigrationManifestDocument{
		formatVersion: document.formatVersion, generationDigest: document.generationDigest,
		provider: document.provider, bindingDigest: document.bindingDigest,
		payload:       append([]byte(nil), document.payload...),
		reviewedModel: append([]byte(nil), document.reviewedModel...),
	}
}

func validateMigrationManifestDocument(document MigrationManifestDocument, generationDigest SchemaDigest, provider Provider) ([]byte, error) {
	expectedBinding := migrationManifestBinding(document.generationDigest, document.provider, document.payload)
	if document.formatVersion == migrationManifestModelDocumentFormatVersion && len(document.reviewedModel) != 0 {
		expectedBinding = migrationManifestModelBinding(document.generationDigest, document.provider, document.payload, document.reviewedModel)
	} else if document.formatVersion != migrationManifestDocumentFormatVersion || len(document.reviewedModel) != 0 {
		return nil, fmt.Errorf("generated migration manifest format is invalid")
	}
	if document.generationDigest == (SchemaDigest{}) || document.provider == "" ||
		document.generationDigest != generationDigest || document.provider != provider ||
		document.bindingDigest != expectedBinding {
		return nil, fmt.Errorf("generated migration manifest identity is invalid")
	}
	return append([]byte(nil), document.payload...), nil
}

func migrationManifestModelBinding(generationDigest SchemaDigest, provider Provider, payload, reviewedModel []byte) SchemaDigest {
	manifest := migrationManifestBinding(generationDigest, provider, payload)
	model := sha256.Sum256(reviewedModel)
	return sha256.Sum256(append(manifest[:], model[:]...))
}

func migrationManifestBinding(generationDigest SchemaDigest, provider Provider, payload []byte) SchemaDigest {
	hash := sha256.New()
	_, _ = hash.Write([]byte("golem-reviewed-migration-manifest-v1\x00"))
	_, _ = hash.Write(generationDigest[:])
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(provider))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write(payload)
	var result SchemaDigest
	copy(result[:], hash.Sum(nil))
	return result
}

type schemaBundlePreparation struct {
	active     schemaBundlePreparationSlot
	historical schemaBundlePreparationSlot
}

type schemaBundlePreparationSlot struct {
	once  sync.Once
	value any
	err   error
}

// SchemaBundle is the immutable deployable schema registry embedded in the
// generated application binary. It contains canonical logical, contract, and
// provider documents without exposing compiler or physical-schema types.
type SchemaBundle struct {
	formatVersion      uint16
	generationDigest   SchemaDigest
	generatorVersion   string
	templateABIVersion string
	model              SchemaDocument
	contract           SchemaDocument
	providers          []ProviderSchemaDocument
	preparation        *schemaBundlePreparation
}

// GeneratedSchemaBundle builds the application's schema bundle from its
// generation digest, generator and template ABI versions, model and contract
// documents, and provider documents, copying each. It is called by generated
// code; applications do not call it directly.
func GeneratedSchemaBundle(generationDigest SchemaDigest, generatorVersion, templateABIVersion string, model, contract SchemaDocument, providers ...ProviderSchemaDocument) SchemaBundle {
	bundle := SchemaBundle{
		preparation:   &schemaBundlePreparation{},
		formatVersion: SchemaBundleFormatVersion, generationDigest: generationDigest,
		generatorVersion: generatorVersion, templateABIVersion: templateABIVersion,
		model: model.clone(), contract: contract.clone(),
		providers: make([]ProviderSchemaDocument, len(providers)),
	}
	for index, provider := range providers {
		bundle.providers[index] = provider.clone()
	}
	return bundle
}

// FormatVersion returns the bundle's format version, SchemaBundleFormatVersion
// for a bundle built by GeneratedSchemaBundle.
func (bundle SchemaBundle) FormatVersion() uint16 { return bundle.formatVersion }

// GenerationDigest returns the bundle's generation digest.
func (bundle SchemaBundle) GenerationDigest() SchemaDigest { return bundle.generationDigest }

// GeneratorVersion returns the version of the generator that produced the
// bundle.
func (bundle SchemaBundle) GeneratorVersion() string { return bundle.generatorVersion }

// TemplateABIVersion returns the generated template ABI version.
func (bundle SchemaBundle) TemplateABIVersion() string { return bundle.templateABIVersion }

// Model returns a copy of the logical model document.
func (bundle SchemaBundle) Model() SchemaDocument { return bundle.model.clone() }

// Contract returns a copy of the contract document.
func (bundle SchemaBundle) Contract() SchemaDocument { return bundle.contract.clone() }

// Providers returns copies of the provider schema documents.
func (bundle SchemaBundle) Providers() []ProviderSchemaDocument {
	result := make([]ProviderSchemaDocument, len(bundle.providers))
	for index, provider := range bundle.providers {
		result[index] = provider.clone()
	}
	return result
}

// MigrationManifest returns the selected provider's generation-bound reviewed
// manifest as copy-isolated canonical bytes. The document representation and
// binding details remain private to the bundle.
func (bundle SchemaBundle) MigrationManifest(provider Provider) ([]byte, error) {
	for _, document := range bundle.providers {
		if document.provider != provider {
			continue
		}
		if !document.hasMigration {
			return nil, fmt.Errorf("generated provider has no reviewed migration manifest")
		}
		return validateMigrationManifestDocument(document.migration, bundle.generationDigest, provider)
	}
	return nil, fmt.Errorf("generated provider is absent")
}

// ReviewedMigrationModel returns a copy of the reviewed migration model bytes
// for provider. It returns nil and no error when the provider has no reviewed
// migration manifest or its manifest carries no model, and an error when the
// provider is absent or its manifest fails the bundle's identity check.
func (bundle SchemaBundle) ReviewedMigrationModel(provider Provider) ([]byte, error) {
	for _, document := range bundle.providers {
		if document.provider == provider {
			if !document.hasMigration {
				return nil, nil
			}
			if _, err := validateMigrationManifestDocument(document.migration, bundle.generationDigest, provider); err != nil {
				return nil, err
			}
			return append([]byte(nil), document.migration.reviewedModel...), nil
		}
	}
	return nil, fmt.Errorf("generated provider is absent")
}

// RuntimePrepareSchemaBundle runs initialize at most once per bundle and slot
// (active or historical, shared by copies of the bundle) and returns its cached
// result; for a bundle not built by GeneratedSchemaBundle it runs initialize on
// every call. It is called by the golem runtime; applications do not call it
// directly.
func RuntimePrepareSchemaBundle(bundle SchemaBundle, historical bool, initialize func() (any, error)) (any, error) {
	if initialize == nil {
		return nil, fmt.Errorf("schema bundle preparation requires an initializer")
	}
	if bundle.preparation == nil {
		return initialize()
	}
	slot := &bundle.preparation.active
	if historical {
		slot = &bundle.preparation.historical
	}
	slot.once.Do(func() { slot.value, slot.err = initialize() })
	return slot.value, slot.err
}

// RuntimeSameSchemaBundle reports whether left and right are copies of one
// bundle built by GeneratedSchemaBundle. It is called by the golem runtime;
// applications do not call it directly.
func RuntimeSameSchemaBundle(left, right SchemaBundle) bool {
	return left.preparation != nil && left.preparation == right.preparation
}
