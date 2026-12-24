package ir

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestHistoricalContractV8RetainedSourceProvenance pins the frozen v8 decoder
// files, read in a fixed order, and their fixture to the v0.11.5 release. The
// fixture is extracted byte-for-byte from that release's
// runtime/testdata/p5social zz_golem_registry.gen.go, named by its source
// SHA256, whose GeneratedSchemaDocument declares the contract fingerprint the
// decoding test checks.
func TestHistoricalContractV8RetainedSourceProvenance(t *testing.T) {
	if historicalContractV8Release != "v0.11.5" || historicalContractV8TypesSHA256 != "e960b416ee6364c12027f276b048f4df842d74d295a36652e55f0a00794ff49d" || historicalContractV8CanonicalSHA256 != "2103848c8d576a8e418e1cb6d815cdb5587e5d38cd2d9ebedde522bbc2e2590b" {
		t.Fatal("released ContractIR-v8 provenance changed")
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate retained decoder")
	}
	var adapted []byte
	for _, name := range []string{"historical_contract_v8.go", "historical_contract_v8_model_shape.go", "historical_contract_v8_event_shape.go", "historical_contract_v8_operation_shape.go", "historical_contract_v8_normalize.go"} {
		content, err := os.ReadFile(filepath.Join(filepath.Dir(source), name))
		if err != nil {
			t.Fatal(err)
		}
		adapted = append(adapted, content...)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(adapted)); got != "a742011dfbc63f9c0b9b2062b82bd12a688bb51fcc28a012910c27abd178c1e3" || bytes.Count(adapted, []byte("\n")) != 641 {
		t.Fatalf("retained adaptation changed: sha256=%s lines=%d", got, bytes.Count(adapted, []byte("\n")))
	}
	const releasedGeneratedSourceSHA256 = "f5359217b7e1d75f5a14735a44a224e97ee4c4cb22f777758e6148bb901eafc8"
	if len(releasedGeneratedSourceSHA256) != 64 {
		t.Fatal("invalid fixture provenance")
	}
	fixture := releasedContractV8Fixture(t)
	if got := fmt.Sprintf("%x", sha256.Sum256(fixture)); got != "98f4ef8c5e232b66f6c1b0bdfee5400d59b0d92cfc41c2e11ecefd8c4fcfcf77" || len(fixture) != 10373 {
		t.Fatalf("released fixture changed: sha256=%s bytes=%d", got, len(fixture))
	}
}
