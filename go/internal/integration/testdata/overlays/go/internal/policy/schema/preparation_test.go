package schema

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestPreparedReviewedModelEvidenceUsesTheBundleLifetime(t *testing.T) {
	base, _ := testBundle(t)
	var model compilerir.ModelIR
	if err := json.Unmarshal(base.Model().Bytes(), &model); err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.MarshalIndent(model, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	snapshot = append(snapshot, '\n')
	model.Enums = append(model.Enums, compilerir.EnumIR{ID: compilerir.EnumID(testID(201)), Go: compilerir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "DisplayState"}, LogicalName: "DisplayState", Values: []compilerir.EnumValueIR{{ID: compilerir.EnumValueID(testID(202)), GoName: "Ready", WireValue: "ready"}}})
	payload, err := compilerir.CanonicalModel(model)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := compilerir.ModelFingerprint(model)
	if err != nil {
		t.Fatal(err)
	}
	modelDocument := golem.GeneratedSchemaDocument(base.Model().FormatVersion(), base.Model().CanonicalVersion(), digest(t, string(fingerprint)), payload)
	providers := base.Providers()
	for index, provider := range providers {
		document := golem.GeneratedMigrationManifestDocumentWithModel(base.GenerationDigest(), provider.Provider(), []byte("{}"), snapshot)
		providers[index] = golem.GeneratedProviderSchemaDocumentWithMigration(provider.Provider(), provider.SystemFingerprint(), provider.Schema(), document)
	}
	bundle := golem.GeneratedSchemaBundle(base.GenerationDigest(), base.GeneratorVersion(), base.TemplateABIVersion(), modelDocument, base.Contract(), providers...)
	first, err := PrepareActive(bundle)
	if err != nil {
		t.Fatal(err)
	}
	second, err := PrepareActive(bundle)
	if err != nil || first != second {
		t.Fatalf("reviewed evidence was not prepared once: %v", err)
	}
	for _, provider := range providers {
		if got := second.ReviewedModelFingerprint(provider.Provider()); got != compilerir.Fingerprint(base.Model().Fingerprint().String()) {
			t.Fatalf("reviewed fingerprint=%s", got)
		}
	}
}

func TestPreparedExtensionReceiversAreCompleteDeduplicatedAndOwned(t *testing.T) {
	method := func(name string) compilerir.AttachedMethodIR {
		return compilerir.AttachedMethodIR{Instance: true, PackagePath: "example.test/app", Receiver: compilerir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "Handlers"}, Name: name}
	}
	codec := method("CacheKey")
	contract := compilerir.ContractIR{
		ExtensionReceivers: []compilerir.GoNamedTypeIR{{PackagePath: "example.test/app", Name: "Handlers"}},
		CustomOperations:   []compilerir.CustomOperationContractIR{{Resolver: method("Query")}, {Resolver: method("Mutation")}, {Resolver: compilerir.AttachedMethodIR{PackagePath: "example.test/app", Name: "Legacy"}}},
		TxOperations:       []compilerir.TxOperationContractIR{{Operation: method("Run")}},
		Models:             []compilerir.ModelContractIR{{Computed: []compilerir.ComputedFieldContractIR{{Resolver: method("Computed")}, {Resolver: method("Batch"), Batch: &compilerir.ComputedBatchContractIR{Loader: method("Batch"), CacheKey: &codec}}}}},
	}
	receivers, err := extensionReceiverInventory(contract)
	if err != nil {
		t.Fatal(err)
	}
	prepared := &Prepared{extensionReceivers: receivers}
	first := prepared.ExtensionReceivers()
	if len(first) != 6 {
		t.Fatalf("required instance methods = %d, want 6", len(first))
	}
	for index, name := range []string{"Batch", "CacheKey", "Computed", "Mutation", "Query", "Run"} {
		if first[index] != (golem.RuntimeExtensionDeclaration{PackagePath: "example.test/app", Receiver: "Handlers", Method: name}) {
			t.Fatalf("instance declaration %d = %#v", index, first[index])
		}
	}
	first[0].Method = "corrupted"
	if prepared.ExtensionReceivers()[0].Method != "Batch" {
		t.Fatal("returned inventory mutated prepared metadata")
	}
	contract.CustomOperations[0].Resolver.Receiver = compilerir.GoNamedTypeIR{}
	if _, err := extensionReceiverInventory(contract); err == nil {
		t.Fatal("malformed instance receiver was admitted")
	}
}

func TestBundlePreparationReusesImmutableRegistry(t *testing.T) {
	bundle, _ := testBundle(t)
	first, err := New(bundle)
	if err != nil {
		t.Fatal(err)
	}
	second, err := New(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("the same immutable bundle rebuilt its runtime registry")
	}
}

func TestBundlePreparationConcurrentRegistry(t *testing.T) {
	bundle, _ := testBundle(t)
	registries := make(chan *Registry, 16)
	var wait sync.WaitGroup
	for range 16 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			registry, err := New(bundle)
			if err != nil {
				t.Error(err)
				return
			}
			registries <- registry
		}()
	}
	wait.Wait()
	close(registries)
	var first *Registry
	for registry := range registries {
		if first == nil {
			first = registry
		}
		if first != registry {
			t.Fatal("concurrent Open prepared separate registries")
		}
	}
}

func TestPreparedCompilationRemainsOwnedByItsCaller(t *testing.T) {
	bundle, _ := testBundle(t)
	first, err := DecodeActive(bundle)
	if err != nil {
		t.Fatal(err)
	}
	first.Model.Models[0].Fields[0].GoName = "changed"
	first.Contract.Models[0].Fields[0].GraphQLName = "changed"
	second, err := DecodeActive(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if second.Model.Models[0].Fields[0].GoName == "changed" || second.Contract.Models[0].Fields[0].GraphQLName == "changed" {
		t.Fatal("owned compilation copy mutated cached metadata")
	}
}

func TestPreparedMetadataDoesNotRequireProviderInventory(t *testing.T) {
	full, _ := testBundle(t)
	bundle := golem.GeneratedSchemaBundle(full.GenerationDigest(), full.GeneratorVersion(), full.TemplateABIVersion(), full.Model(), full.Contract())
	if _, err := PrepareActive(bundle); err != nil {
		t.Fatal(err)
	}
	if _, err := New(bundle); err == nil {
		t.Fatal("runtime accepted omitted provider inventory")
	}
	if _, err := DecodeActive(bundle); err != nil {
		t.Fatal("registry refusal poisoned metadata admission", err)
	}
}

func TestBundlePreparationRejectsSubstitutedOpaqueValues(t *testing.T) {
	source, _ := testBundle(t)
	prepared, err := PrepareActive(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name  string
		value any
	}{
		{"different bundle", prepared}, {"wrong type", struct{}{}}, {"typed nil", (*Prepared)(nil)},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			badContract := golem.GeneratedSchemaDocument(source.Contract().FormatVersion(), source.Contract().CanonicalVersion(), golem.SchemaDigest{}, source.Contract().Bytes())
			target := golem.GeneratedSchemaBundle(source.GenerationDigest(), source.GeneratorVersion(), source.TemplateABIVersion(), source.Model(), badContract, source.Providers()...)
			if _, err := golem.RuntimePrepareSchemaBundle(target, false, func() (any, error) { return scenario.value, nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := PrepareActive(target); !isSchemaFailure(err, CodeBundle, "preparation", "prepared metadata does not belong to this bundle and admission mode") {
				t.Fatalf("substitution result=%v", err)
			}
		})
	}
}

func TestBundlePreparationSeparatesAdmissionModes(t *testing.T) {
	bundle, _ := testBundle(t)
	active, err := PrepareActive(bundle)
	if err != nil {
		t.Fatal(err)
	}
	historical, err := prepareBundle(bundle, true)
	if err != nil {
		t.Fatal(err)
	}
	if active == historical {
		t.Fatal("historical and active admission share a preparation")
	}
	target := golem.GeneratedSchemaBundle(bundle.GenerationDigest(), bundle.GeneratorVersion(), bundle.TemplateABIVersion(), bundle.Model(), bundle.Contract(), bundle.Providers()...)
	if _, err := NewHistorical(target); err != nil {
		t.Fatal(err)
	}
	historicalValue, err := golem.RuntimePrepareSchemaBundle(target, true, func() (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := golem.RuntimePrepareSchemaBundle(target, false, func() (any, error) { return historicalValue, nil }); err != nil {
		t.Fatal(err)
	}

	if _, err := PrepareActive(target); !isSchemaFailure(err, CodeBundle, "preparation", "prepared metadata does not belong to this bundle and admission mode") {
		t.Fatalf("wrong-mode result=%v", err)
	}
}

func TestBundlePreparationKeepsValidationErrorsIsolated(t *testing.T) {
	full, _ := testBundle(t)
	bad := golem.GeneratedSchemaDocument(full.Model().FormatVersion(), full.Model().CanonicalVersion(), golem.SchemaDigest{}, full.Model().Bytes())
	bundle := golem.GeneratedSchemaBundle(full.GenerationDigest(), full.GeneratorVersion(), full.TemplateABIVersion(), bad, full.Contract(), full.Providers()...)
	_, first := New(bundle)
	var detail *Error
	if !errors.As(first, &detail) {
		t.Fatalf("error=%v", first)
	}
	detail.Code = "changed"
	_, second := New(bundle)
	if !errors.As(second, &detail) || detail.Code != CodeFingerprint {
		t.Fatalf("validation error was shared: %v", second)
	}
}

func TestBundlePreparationConcurrentConsumers(t *testing.T) {
	bundle, _ := testBundle(t)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for consumer := range 16 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			prepared, err := PrepareActive(bundle)
			if err != nil {
				t.Error(err)
				return
			}
			switch consumer % 4 {
			case 0:
				_, err = prepared.Registry()
			case 1:
				compilation, copyErr := prepared.Compilation()
				err = copyErr
				if err == nil {
					compilation.Model.Models[0].Fields[0].GoName = "owned"
				}
			case 2:
				_, err = prepared.Arguments()
			case 3:
				err = prepared.ValidateInvalidations()
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wait.Wait()
}
