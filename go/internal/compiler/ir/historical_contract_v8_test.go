package ir

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func releasedContractV8Fixture(t *testing.T) []byte {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate fixture")
	}
	payload, err := os.ReadFile(filepath.Join(filepath.Dir(source), "testdata", "contract_v8_v0115_p5social.json"))
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestHistoricalContractV8ReleasedV0115CanonicalBytesAndFingerprint(t *testing.T) {
	payload := releasedContractV8Fixture(t)
	contract, err := DecodeHistoricalContractV8(payload)
	if err != nil {
		t.Fatal(err)
	}
	if contract.FormatVersion != 8 || contract.GraphQLABIVersion != 6 || len(contract.Models) != 6 {
		t.Fatalf("released contract projection lost structure: format=%d abi=%d models=%d", contract.FormatVersion, contract.GraphQLABIVersion, len(contract.Models))
	}
	for _, model := range contract.Models {
		for _, field := range model.Fields {
			if field.NestedWrites != "" {
				t.Fatalf("historical projection invented a nested write level on %s", field.FieldID)
			}
		}
	}
	fingerprint, err := FingerprintHistoricalContractV8(payload)
	if err != nil || fingerprint != "06937880b7c39938f37d66fe8ae5a19959835f880dba30e53d7b7bcc6c54b7b0" {
		t.Fatalf("original released fingerprint=%s error=%v", fingerprint, err)
	}
	if _, err := CanonicalContract(contract); err == nil {
		t.Fatal("retained projection masquerades as an active current contract")
	}
}

func TestHistoricalContractV8RejectsCurrentOnlyMembersAndOtherVersions(t *testing.T) {
	payload := releasedContractV8Fixture(t)
	relabelled := bytes.Replace(payload, []byte(`"modes":["visible"]`), []byte(`"modes":["visible"],"nestedWrites":"write"`), 1)
	if bytes.Equal(relabelled, payload) {
		t.Fatal("fixture has no visible field to relabel")
	}
	if _, err := DecodeHistoricalContractV8(relabelled); err == nil || !strings.Contains(err.Error(), "nestedWrites") {
		t.Fatalf("format-9 member entered a format-8 document: %v", err)
	}
	current := bytes.Replace(payload, []byte(`{"formatVersion":8,`), []byte(`{"formatVersion":9,`), 1)
	if _, err := DecodeHistoricalContractV8(current); err == nil {
		t.Fatal("format-9 document decoded as historical format 8")
	}
	spaced := bytes.Replace(payload, []byte(`{"formatVersion":8,`), []byte(`{"formatVersion":8, `), 1)
	if _, err := DecodeHistoricalContractV8(spaced); err == nil {
		t.Fatal("non-canonical released bytes were accepted")
	}
}
