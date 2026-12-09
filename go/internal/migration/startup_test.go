package migration

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
)

func TestReviewedStartupAcceptsOnlyProvenOutputEnumChanges(t *testing.T) {
	for _, name := range []string{"legacy exact", "output enum", "missing proof", "wrong head", "malformed proof", "wrong provider", "stored change"} {
		t.Run(name, func(t *testing.T) {
			reviewed := ir.CanonicalEmptyModel()
			reviewed.Providers = []ir.Provider{ir.SQLite}
			active := reviewed
			if name != "legacy exact" {
				active.Enums = []ir.EnumIR{{ID: "00000000000000000000000000000001", LogicalName: "DisplayState", Values: []ir.EnumValueIR{{ID: "00000000000000000000000000000002", GoName: "Ready", WireValue: "ready"}}}}
			}
			if name == "stored change" {
				active.Models = []ir.ModelDeclIR{{ID: "00000000000000000000000000000003", LogicalName: "Changed"}}
			}
			canonical, err := ir.CanonicalModel(reviewed)
			if err != nil {
				t.Fatal(err)
			}
			var normalized ir.ModelIR
			if err := json.Unmarshal(canonical, &normalized); err != nil {
				t.Fatal(err)
			}
			if name == "wrong head" {
				normalized.Enums = active.Enums
			}
			proof, _ := json.MarshalIndent(normalized, "", "  ")
			proof = append(proof, '\n')
			if name == "missing proof" || name == "legacy exact" {
				proof = nil
			}
			if name == "malformed proof" {
				proof = canonical
			}
			bindingProvider := golem.SQLite
			if name == "wrong provider" {
				bindingProvider = golem.PostgreSQL
			}
			bundle, expected := reviewedStartupBundle(t, reviewed, active, proof, bindingProvider)
			_, err = PrepareReviewedStartup(bundle, golem.SQLite, expected)
			accepted := name == "legacy exact" || name == "output enum"
			if accepted && err != nil {
				t.Fatalf("valid startup refused: %v", err)
			}
			if !accepted && err == nil {
				t.Fatal("unproven reviewed model accepted")
			}
		})
	}
}

func reviewedStartupBundle(t *testing.T, reviewed, active ir.ModelIR, proof []byte, bindingProvider golem.Provider) (golem.SchemaBundle, physical.PhysicalSchema) {
	t.Helper()
	expected := schema()
	physicalFingerprint, err := physical.PhysicalFingerprint(expected)
	if err != nil {
		t.Fatal(err)
	}
	physicalPayload, err := physical.CanonicalEncode(expected)
	if err != nil {
		t.Fatal(err)
	}
	systemFingerprint, err := physical.SystemFingerprint(expected.Provider, expected.System)
	if err != nil {
		t.Fatal(err)
	}
	reviewedFingerprint, _ := ir.ModelFingerprint(reviewed)
	content := []byte("SELECT 1;")
	entry := ManifestEntry{
		ID: "001", Files: []FileChecksum{{Path: "001.sql", SHA256: Checksum(content)}},
		BeforeModel: Digest(reviewedFingerprint), AfterModel: Digest(reviewedFingerprint),
		BeforePhysical: Digest(physicalFingerprint.String()), AfterPhysical: Digest(physicalFingerprint.String()),
		BeforeSnapshot: expected, AfterSnapshot: expected, UnmanagedAllowlistDigest: allowlistDigest(expected),
	}
	entry.ChainHash = ChainHash(entry)
	manifest, err := EncodeManifest(testManifest(entry), map[string][]byte{"001.sql": content})
	if err != nil {
		t.Fatal(err)
	}
	generation := golem.SchemaDigest{1}
	migrationDocument := golem.GeneratedMigrationManifestDocument(generation, bindingProvider, manifest)
	if proof != nil {
		migrationDocument = golem.GeneratedMigrationManifestDocumentWithModel(generation, bindingProvider, manifest, proof)
	}
	modelPayload, _ := ir.CanonicalModel(active)
	modelFingerprint, _ := ir.ModelFingerprint(active)
	contract := ir.ContractIR{FormatVersion: ir.ContractFormatVersion}
	contractPayload, _ := ir.CanonicalContract(contract)
	contractFingerprint, _ := ir.ContractFingerprint(contract)
	modelDocument := golem.GeneratedSchemaDocument(uint32(ir.ModelFormatVersion), uint32(ir.CanonicalFormatVersion), startupDigest(t, string(modelFingerprint)), modelPayload)
	contractDocument := golem.GeneratedSchemaDocument(uint32(ir.ContractFormatVersion), uint32(ir.CanonicalFormatVersion), startupDigest(t, string(contractFingerprint)), contractPayload)
	providerDocument := golem.GeneratedProviderSchemaDocumentWithMigration(golem.SQLite, startupDigest(t, systemFingerprint.String()),
		golem.GeneratedSchemaDocument(uint32(expected.Version), uint32(expected.CanonicalVersion), startupDigest(t, physicalFingerprint.String()), physicalPayload), migrationDocument)
	return golem.GeneratedSchemaBundle(generation, "test", "test", modelDocument, contractDocument, providerDocument), expected
}

func startupDigest(t *testing.T, value string) golem.SchemaDigest {
	t.Helper()
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("invalid fixture digest %s: %v", value, err)
	}
	var digest golem.SchemaDigest
	copy(digest[:], decoded)
	return digest
}
