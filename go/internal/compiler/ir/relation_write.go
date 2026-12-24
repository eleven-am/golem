package ir

import "fmt"

// NestedWriteLevel is the resolved client write level of one relation field.
// It is serialized into FieldContractIR.NestedWrites of every relation field.
type NestedWriteLevel string

const (
	// NestedNone offers clients no relation input.
	NestedNone NestedWriteLevel = "none"
	// NestedConnect offers clients connect, disconnect and set; a create
	// input offers connect only.
	NestedConnect NestedWriteLevel = "connect"
	// NestedWrite offers clients every nested action the shape allows.
	NestedWrite NestedWriteLevel = "write"
)

// ParseNestedWriteLevel maps a declared level name to its level. It reports
// false for any other value.
func ParseNestedWriteLevel(value string) (NestedWriteLevel, bool) {
	switch level := NestedWriteLevel(value); level {
	case NestedNone, NestedConnect, NestedWrite:
		return level, true
	}
	return "", false
}

// RelationWriteRule is the nested write rule of the relation field this
// contract describes: its modes and its resolved client level.
func (field FieldContractIR) RelationWriteRule() RelationWriteRule {
	return RelationWriteRule{Modes: field.Modes, Level: field.NestedWrites}
}

var nestedWriteLevelConstants = map[NestedWriteLevel]string{
	NestedNone:    "NestedNone",
	NestedConnect: "NestedConnect",
	NestedWrite:   "NestedWrite",
}

// NestedWriteLevelConstant maps the name of an exported golem level constant
// (NestedNone, NestedConnect or NestedWrite) to its level. It reports false
// for any other name.
func NestedWriteLevelConstant(name string) (NestedWriteLevel, bool) {
	for level, constant := range nestedWriteLevelConstants {
		if constant == name {
			return level, true
		}
	}
	return "", false
}

// ConstantName is the exported golem constant that declares level, such as
// NestedWrite, or "" for a value outside the vocabulary.
func (level NestedWriteLevel) ConstantName() string {
	return nestedWriteLevelConstants[level]
}

// DefaultNestedWriteLevel is the level of a relation field that no tag, model
// option or schema-wide declaration names: connect for a belongs_to source
// field and none for every other relation endpoint.
func DefaultNestedWriteLevel(relation RelationFieldIR) NestedWriteLevel {
	if relation.Role == RelationSource && relation.Kind == RelationBelongsTo {
		return NestedConnect
	}
	return NestedNone
}

// RelationWriteAction is the closed nested relation action vocabulary, in the
// order of golem.MutationRelationAction and the mutation IR operations.
type RelationWriteAction uint8

const (
	RelationWriteCreate RelationWriteAction = iota + 1
	RelationWriteCreateMany
	RelationWriteConnect
	RelationWriteConnectOrCreate
	RelationWriteDisconnect
	RelationWriteSet
	RelationWriteUpdate
	RelationWriteUpdateMany
	RelationWriteUpsert
	RelationWriteDelete
	RelationWriteDeleteMany
)

var relationWriteActionNames = [...]string{
	RelationWriteCreate:          "create",
	RelationWriteCreateMany:      "createMany",
	RelationWriteConnect:         "connect",
	RelationWriteConnectOrCreate: "connectOrCreate",
	RelationWriteDisconnect:      "disconnect",
	RelationWriteSet:             "set",
	RelationWriteUpdate:          "update",
	RelationWriteUpdateMany:      "updateMany",
	RelationWriteUpsert:          "upsert",
	RelationWriteDelete:          "delete",
	RelationWriteDeleteMany:      "deleteMany",
}

// RelationWriteActions returns the whole action vocabulary in its canonical
// order.
func RelationWriteActions() []RelationWriteAction {
	result := make([]RelationWriteAction, 0, len(relationWriteActionNames)-1)
	for action := RelationWriteCreate; action <= RelationWriteDeleteMany; action++ {
		result = append(result, action)
	}
	return result
}

// RelationWriteActionNamed maps a GraphQL relation input field name to its
// action. It reports false for any name outside the vocabulary.
func RelationWriteActionNamed(name string) (RelationWriteAction, bool) {
	for _, action := range RelationWriteActions() {
		if relationWriteActionNames[action] == name {
			return action, true
		}
	}
	return 0, false
}

// GraphQLName is the action's field name in generated relation inputs.
func (action RelationWriteAction) GraphQLName() string {
	if action < RelationWriteCreate || action > RelationWriteDeleteMany {
		return fmt.Sprintf("RelationWriteAction(%d)", uint8(action))
	}
	return relationWriteActionNames[action]
}

// WriteAudience names who authored a nested write. Client input is the
// generated GraphQL surface: its SDL and the binder that lowers it. Server
// input is typed Go code running in the application.
type WriteAudience uint8

const (
	AudienceClient WriteAudience = iota + 1
	AudienceServer
)

// ParentInput is the kind of input that contains a nested write.
type ParentInput uint8

const (
	ParentCreate ParentInput = iota + 1
	ParentUpdate
)

// RelationWriteRule is the authoritative "may this relation be written, and
// with which actions" rule of one relation field: its contract modes and its
// resolved client level. Structural feasibility, such as cardinality,
// requiredness and optimistic concurrency, belongs to the renderers and the
// binder.
type RelationWriteRule struct {
	Modes []FieldMode
	Level NestedWriteLevel
}

// OffersRelationUpdates reports whether the update input of the model may
// carry nested relation writes. A model with optimistic concurrency offers
// none, because nested relation writes carry no per-row expectation; its
// update is guarded by one expected version instead.
func (model ModelDeclIR) OffersRelationUpdates() bool {
	return model.OptimisticConcurrency == nil
}

// RelationWritePermission is the outcome of RelationWriteRule.Allowed: for
// each action, either permission or the reason it is refused. The zero value
// was never evaluated and refuses every action.
type RelationWritePermission struct {
	evaluated bool
	refusals  [RelationWriteDeleteMany + 1]string
}

// Allowed evaluates the rule for one audience and containing input. Hidden
// and read-only relations refuse every action; an immutable relation is
// writable only inside a create input. Clients are also refused internal and
// system relations, and are limited to the actions of the relation's level.
// Server input is never limited by the level. An unknown audience or parent
// input refuses every action.
func (rule RelationWriteRule) Allowed(audience WriteAudience, parent ParentInput) RelationWritePermission {
	permission := RelationWritePermission{evaluated: true}
	if parent != ParentCreate && parent != ParentUpdate {
		permission.refuseAll(fmt.Sprintf("unknown nested write parent input %d", uint8(parent)))
		return permission
	}
	if reason := rule.modeRefusal(audience, parent); reason != "" {
		permission.refuseAll(reason)
		return permission
	}
	switch audience {
	case AudienceServer:
	case AudienceClient:
		permission.limitToClientLevel(rule.Level, parent)
	default:
		permission.refuseAll(fmt.Sprintf("unknown nested write audience %d", uint8(audience)))
	}
	return permission
}

func (permission *RelationWritePermission) limitToClientLevel(level NestedWriteLevel, parent ParentInput) {
	switch level {
	case NestedWrite:
	case NestedConnect:
		for _, action := range RelationWriteActions() {
			if !connectLevelAction(action, parent) {
				permission.refusals[action] = "relation accepts only connect, disconnect and set from clients (nested=connect)"
			}
		}
	case NestedNone:
		permission.refuseAll("relation accepts no nested writes from clients (nested=none)")
	default:
		permission.refuseAll(fmt.Sprintf("relation has no resolved nested write level (%q)", level))
	}
}

func (rule RelationWriteRule) modeRefusal(audience WriteAudience, parent ParentInput) string {
	switch {
	case HasMode(rule.Modes, ModeHidden):
		return "hidden relation is not writable"
	case HasMode(rule.Modes, ModeReadOnly):
		return "read-only relation is not writable"
	case audience == AudienceClient && HasMode(rule.Modes, ModeInternal):
		return "internal relation is not writable by clients"
	case audience == AudienceClient && HasMode(rule.Modes, ModeSystem):
		return "system relation is not writable by clients"
	case parent != ParentCreate && HasMode(rule.Modes, ModeImmutable):
		return "immutable relation is writable only during create"
	}
	return ""
}

func connectLevelAction(action RelationWriteAction, parent ParentInput) bool {
	if action == RelationWriteConnect {
		return true
	}
	return parent == ParentUpdate && (action == RelationWriteDisconnect || action == RelationWriteSet)
}

func (permission *RelationWritePermission) refuseAll(reason string) {
	for _, action := range RelationWriteActions() {
		permission.refusals[action] = reason
	}
}

// Permits reports whether action is allowed.
func (permission RelationWritePermission) Permits(action RelationWriteAction) bool {
	return permission.Refusal(action) == ""
}

// Refusal returns why action is refused, or "" when it is allowed. An action
// outside the vocabulary is always refused.
func (permission RelationWritePermission) Refusal(action RelationWriteAction) string {
	if action < RelationWriteCreate || action > RelationWriteDeleteMany {
		return fmt.Sprintf("unknown nested relation action %d", uint8(action))
	}
	if !permission.evaluated {
		return "nested write permission was not evaluated"
	}
	return permission.refusals[action]
}

// Any reports whether at least one action is allowed.
func (permission RelationWritePermission) Any() bool {
	for _, action := range RelationWriteActions() {
		if permission.Permits(action) {
			return true
		}
	}
	return false
}
