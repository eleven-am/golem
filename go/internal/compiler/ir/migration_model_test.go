package ir

import (
	"encoding/json"
	"testing"
)

func TestMigrationModelKeepsStorageEnumsAndAllOtherModelMeaning(t *testing.T) {
	enumID := EnumID("00000000000000000000000000000040")
	for _, stored := range []string{"output", "column", "list"} {
		t.Run(stored, func(t *testing.T) {
			before := validModelFixture()
			before.Enums = []EnumIR{{ID: enumID, LogicalName: "DisplayState", Values: []EnumValueIR{{ID: "00000000000000000000000000000041", GoName: "Ready", WireValue: "ready"}}}}
			if stored != "output" {
				typ := LogicalTypeIR{Kind: TypeEnum, EnumID: &enumID}
				if stored == "list" {
					element := typ
					typ = LogicalTypeIR{Kind: TypeScalarList, Element: &element}
				}
				before.Models[0].Fields[0].Scalar = &ScalarFieldIR{Type: typ}
			}
			beforeFingerprint, err := MigrationModelFingerprint(before)
			if err != nil {
				t.Fatal(err)
			}
			after := validModelFixture()
			encoded, _ := json.Marshal(before)
			if err := json.Unmarshal(encoded, &after); err != nil {
				t.Fatal(err)
			}
			after.Enums[0].Values[0].WireValue = "done"
			afterFingerprint, err := MigrationModelFingerprint(after)
			if err != nil {
				t.Fatal(err)
			}
			if (beforeFingerprint == afterFingerprint) != (stored == "output") {
				t.Fatalf("%s enum migration identity was incorrect", stored)
			}
			fullBefore, _ := ModelFingerprint(before)
			fullAfter, _ := ModelFingerprint(after)
			if fullBefore == fullAfter {
				t.Fatal("output contract change disappeared from full model identity")
			}
			after.Models[0].LogicalName = "Changed"
			changed, _ := MigrationModelFingerprint(after)
			if changed == beforeFingerprint {
				t.Fatal("non-enum model meaning disappeared from migration identity")
			}
		})
	}
}

func TestReviewedModelRequiresCanonicalEvidenceAndStorageAgreement(t *testing.T) {
	reviewed := validModelFixture()
	canonical, err := CanonicalModel(reviewed)
	if err != nil {
		t.Fatal(err)
	}
	var normalized ModelIR
	if err := json.Unmarshal(canonical, &normalized); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := json.MarshalIndent(normalized, "", "  ")
	snapshot = append(snapshot, '\n')
	active := validModelFixture()
	active.Enums = []EnumIR{{ID: "00000000000000000000000000000040", LogicalName: "DisplayState"}}
	expected, _ := ModelFingerprint(reviewed)
	actual, err := ReviewedModelFingerprint(active, snapshot)
	if err != nil || actual != expected {
		t.Fatalf("reviewed identity=%s err=%v, want %s", actual, err, expected)
	}
	if _, err := ReviewedModelFingerprint(active, canonical); err == nil {
		t.Fatal("noncanonical reviewed evidence accepted")
	}
	active.Models[0].Fields[0].LogicalName = "different"
	if _, err := ReviewedModelFingerprint(active, snapshot); err == nil {
		t.Fatal("changed stored model accepted")
	}
}
