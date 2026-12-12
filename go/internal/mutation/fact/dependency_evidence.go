package fact

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
)

const (
	DependencyFactVersion       uint16 = 5
	DependencyFactCodecIdentity        = "golem.fact.v5"
)

type CommitVisibility struct {
	Writer      [16]byte
	Transaction uint64
}

func DependencyKeyFields(registry *schema.Registry, model policyir.ModelID) []policyir.FieldID {
	modelID := golem.ModelID(model)
	owner, present := registry.Model(modelID)
	if !present {
		return nil
	}
	var fields []policyir.FieldID
	identity := owner.PrimaryKey()
	for _, fieldID := range owner.Fields() {
		field, found := registry.Field(modelID, fieldID)
		relationID, related := field.RelationID()
		if !found || !related {
			continue
		}
		relation, found := registry.RelationEndpoint(modelID, fieldID, relationID)
		if !found {
			continue
		}
		for _, pair := range relation.Correlation() {
			if slices.Contains(identity, pair.ParentFieldID()) {
				continue
			}
			field, ok := registry.Field(modelID, pair.ParentFieldID())
			if !ok {
				continue
			}
			switch field.LogicalType().Kind {
			case compilerir.TypeUUID, compilerir.TypeInt16, compilerir.TypeInt32, compilerir.TypeInt64:
				fields = append(fields, policyir.FieldID(pair.ParentFieldID()))
			}
		}
	}
	slices.SortFunc(fields, func(a, b policyir.FieldID) int { return slices.Compare(a[:], b[:]) })
	return slices.Compact(fields)
}

func (envelope Envelope) WithDependencyEvidence(registry *schema.Registry, after *mutationdecode.Row) (Envelope, error) {
	if envelope.history != nil || envelope.dependencyEvidence {
		return Envelope{}, fmt.Errorf("P4_FACT_INPUT: cannot replace sealed dependency evidence")
	}
	if !envelope.usesPrimaryDependencyIdentity(registry) ||
		envelope.deleteSnapshot != nil && !envelope.matchesDependencyBeforeIdentity(*envelope.deleteSnapshot) {
		return Envelope{}, fmt.Errorf("P4_FACT_INPUT: dependency evidence requires matching primary identities")
	}
	if after != nil {
		fields := DependencyKeyFields(registry, envelope.model)
		available := fields[:0]
		for _, field := range fields {
			if _, present := after.Cell(field); present {
				available = append(available, field)
			}
		}
		if len(available) != 0 {
			image, err := after.Select(registry, available)
			if err != nil {
				return Envelope{}, err
			}
			if image.ModelID() != envelope.model || envelope.action == mutationir.FactDeleted {
				return Envelope{}, fmt.Errorf("P4_FACT_INPUT: dependency after-image disagrees with fact")
			}
			envelope.afterKeys = &image
		}
	}
	envelope.dependencyEvidence = true
	return envelope, nil
}

func (envelope Envelope) AfterDependencyKeys() (mutationdecode.Row, bool) {
	if envelope.afterKeys == nil {
		return mutationdecode.Row{}, false
	}
	return *envelope.afterKeys, true
}

func (envelope Envelope) WithCommitVisibility(commit CommitVisibility) (Envelope, error) {
	if !envelope.dependencyEvidence || envelope.commit != (CommitVisibility{}) ||
		commit.Writer == ([16]byte{}) || commit.Transaction == 0 {
		return Envelope{}, fmt.Errorf("P4_FACT_INPUT: invalid dependency commit visibility")
	}
	envelope.commit = commit
	return envelope, nil
}

func (envelope Envelope) CommitVisibility() (CommitVisibility, bool) {
	return envelope.commit, envelope.commit != (CommitVisibility{})
}

func (e *encoder) dependency(envelope Envelope) error {
	var image []byte
	if envelope.afterKeys != nil {
		var err error
		image, err = encodeRowBlob(*envelope.afterKeys)
		if err != nil {
			return err
		}
	}
	e.bytes(image)
	e.raw(envelope.commit.Writer[:])
	e.u64(envelope.commit.Transaction)
	return e.err
}

func (d *decoder) dependency(envelope *Envelope, registry *schema.Registry) error {
	if !envelope.usesPrimaryDependencyIdentity(registry) {
		return d.fail("dependency evidence requires primary identities")
	}
	payload, err := d.bytes()
	if err != nil {
		return err
	}
	if len(payload) != 0 {
		image, err := DecodeDeleteSnapshot(payload, registry)
		if err != nil {
			return err
		}
		if envelope.action == mutationir.FactDeleted || image.ModelID() != envelope.model ||
			!validDependencyFields(image, DependencyKeyFields(registry, envelope.model)) {
			return d.fail("dependency after-image disagrees with its producer schema")
		}
		envelope.afterKeys = &image
	}
	writer, err := d.fixed16()
	if err != nil {
		return err
	}
	transaction, err := d.u64()
	if err != nil {
		return err
	}
	if (writer == ([16]byte{})) != (transaction == 0) {
		return d.fail("dependency commit visibility is incomplete")
	}
	envelope.dependencyEvidence = true
	envelope.commit = CommitVisibility{Writer: writer, Transaction: transaction}
	return nil
}

func (envelope Envelope) usesPrimaryDependencyIdentity(registry *schema.Registry) bool {
	if registry == nil {
		return false
	}
	model, present := registry.Model(golem.ModelID(envelope.model))
	if !present {
		return false
	}
	for _, current := range []*mutationdecode.Identity{envelope.beforeIdentity, envelope.afterIdentity} {
		if current == nil {
			continue
		}
		declared, present := model.Identity(current.KeyID())
		if !present || declared.Kind() != compilerir.KeyPrimary {
			return false
		}
	}
	return true
}

func (envelope Envelope) matchesDependencyBeforeIdentity(row mutationdecode.Row) bool {
	if envelope.beforeIdentity == nil {
		return false
	}
	for _, component := range envelope.beforeIdentity.Components() {
		cell, present := row.Cell(component.FieldID())
		if !present {
			continue
		}
		value, known := component.PolicyValue()
		if !known || !mutationdecode.EqualCell(cell, mutationdecode.Value(component.FieldID(), value)) {
			return false
		}
	}
	return true
}

func validDependencyFields(row mutationdecode.Row, eligible []policyir.FieldID) bool {
	cells := row.Cells()
	if len(cells) == 0 || len(cells) > len(eligible) {
		return false
	}
	for _, cell := range cells {
		if !slices.Contains(eligible, cell.FieldID()) {
			return false
		}
	}
	return true
}
