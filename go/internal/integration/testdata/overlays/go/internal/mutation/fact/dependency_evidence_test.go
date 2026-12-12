package fact

import (
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/integration/schematest"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
)

func TestDependencyFactValidatesPrivateKeysAgainstProducerSchema(t *testing.T) {
	fixture := schematest.NewSubscribedGraph(t)
	model := policyir.ModelID(fixture.Comment)
	identity, key := policyir.FieldID(fixture.CommentID), policyir.FieldID(fixture.CommentPostID)
	schemaModel, _ := fixture.Registry.Model(fixture.Comment)
	fingerprint, _, _ := schemaModel.EventSchema()
	digest, err := ParseEventSchemaFingerprint(fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	requirement, err := mutationir.NewFactRequirement(mutationir.FactCreated, nil, []policyir.FieldID{identity}, nil)
	if err != nil {
		t.Fatal(err)
	}
	requirement, err = requirement.WithEventSchema(digest)
	if err != nil {
		t.Fatal(err)
	}
	keyValue := policyir.UUIDValue([16]byte{9})
	after, err := mutationdecode.NewRow(fixture.Registry, model, []mutationdecode.Cell{
		mutationdecode.Value(identity, policyir.UUIDValue([16]byte{8})),
		mutationdecode.Value(key, keyValue),
	})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := New(fixture.Registry, digest, EventID{1}, requirement, CausationID{2}, 1, 3, nil, &after)
	if err != nil {
		t.Fatal(err)
	}
	evidenced, err := legacy.WithDependencyEvidence(fixture.Registry, &after)
	if err != nil {
		t.Fatal(err)
	}
	commit := CommitVisibility{Writer: [16]byte{3}, Transaction: 10}
	evidenced, err = evidenced.WithCommitVisibility(commit)
	if err != nil {
		t.Fatal(err)
	}
	for _, before := range []Envelope{legacy, evidenced} {
		row, err := before.OutboxRow(time.Unix(1, 0))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := DecodeOutbox(row.Metadata, row.DeleteSnapshot, fixture.Registry, digest)
		if err != nil {
			t.Fatal(err)
		}
		keys, hasKeys := decoded.AfterDependencyKeys()
		stamp, stamped := decoded.CommitVisibility()
		if before.FormatVersion() == FormatVersion {
			if hasKeys || stamped {
				t.Fatal("legacy fact acquired dependency evidence")
			}
			continue
		}
		if !hasKeys || !stamped || stamp != commit || len(keys.Cells()) != 1 ||
			!mutationdecode.EqualCell(keys.Cells()[0], mutationdecode.Value(key, keyValue)) {
			t.Fatal("the committed key or visibility proof changed during decoding")
		}
	}
	wrong := evidenced
	wrong.eventSchema[0] ^= 0xff
	payload, err := Encode(wrong)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(payload, fixture.Registry, wrong.eventSchema); err == nil {
		t.Fatal("the producer's V5 fact could be assigned a different event schema")
	}
	wrong = evidenced
	wrong.afterKeys = &after
	payload, err = Encode(wrong)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(payload, fixture.Registry, digest); err == nil {
		t.Fatal("an identity field could be repeated in private dependency keys")
	}

	update, err := mutationir.NewUpdateFactRequirement([]policyir.FieldID{identity}, []policyir.FieldID{identity},
		mutationir.DeleteSnapshotStoredScalars, []policyir.FieldID{identity})
	if err != nil {
		t.Fatal(err)
	}
	update, err = update.WithEventSchema(digest)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := New(fixture.Registry, digest, EventID{4}, update, CausationID{5}, 1, 4, &after, &after)
	if err != nil {
		t.Fatal(err)
	}
	moved, err = moved.WithDependencyEvidence(fixture.Registry, &after)
	if err != nil {
		t.Fatal(err)
	}
	inconsistent, err := mutationdecode.NewRow(fixture.Registry, model, []mutationdecode.Cell{
		mutationdecode.Value(identity, policyir.UUIDValue([16]byte{99})),
	})
	if err != nil {
		t.Fatal(err)
	}
	moved.deleteSnapshot = &inconsistent
	row, err := moved.OutboxRow(time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeOutbox(row.Metadata, row.DeleteSnapshot, fixture.Registry, digest); err == nil {
		t.Fatal("the committed before-image could override the primary identity")
	}
}
