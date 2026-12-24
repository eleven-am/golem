package ir

import (
	"strings"
	"testing"
)

func permittedActions(permission RelationWritePermission) []string {
	var names []string
	for _, action := range RelationWriteActions() {
		if permission.Permits(action) {
			names = append(names, action.GraphQLName())
		}
	}
	return names
}

func TestRelationWriteRuleClientLevels(t *testing.T) {
	all := "create createMany connect connectOrCreate disconnect set update updateMany upsert delete deleteMany"
	cases := []struct {
		name   string
		rule   RelationWriteRule
		parent ParentInput
		want   string
	}{
		{"write in create", RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedWrite}, ParentCreate, all},
		{"write in update", RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedWrite}, ParentUpdate, all},
		{"connect in create", RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedConnect}, ParentCreate, "connect"},
		{"connect in update", RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedConnect}, ParentUpdate, "connect disconnect set"},
		{"none in create", RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedNone}, ParentCreate, ""},
		{"none in update", RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedNone}, ParentUpdate, ""},
		{"unresolved level", RelationWriteRule{Modes: []FieldMode{ModeVisible}}, ParentCreate, ""},
		{"hidden write", RelationWriteRule{Modes: []FieldMode{ModeHidden}, Level: NestedWrite}, ParentCreate, ""},
		{"read-only write", RelationWriteRule{Modes: []FieldMode{ModeReadOnly}, Level: NestedWrite}, ParentCreate, ""},
		{"internal write", RelationWriteRule{Modes: []FieldMode{ModeInternal}, Level: NestedWrite}, ParentCreate, ""},
		{"immutable write in create", RelationWriteRule{Modes: []FieldMode{ModeImmutable}, Level: NestedWrite}, ParentCreate, all},
		{"immutable write in update", RelationWriteRule{Modes: []FieldMode{ModeImmutable}, Level: NestedWrite}, ParentUpdate, ""},
		{"immutable connect in create", RelationWriteRule{Modes: []FieldMode{ModeImmutable}, Level: NestedConnect}, ParentCreate, "connect"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			permission := test.rule.Allowed(AudienceClient, test.parent)
			if got := strings.Join(permittedActions(permission), " "); got != test.want {
				t.Fatalf("permitted %q, want %q", got, test.want)
			}
			if permission.Any() != (test.want != "") {
				t.Fatalf("Any() = %v for %q", permission.Any(), test.want)
			}
		})
	}
}

func TestRelationWriteRuleServerIgnoresLevel(t *testing.T) {
	all := "create createMany connect connectOrCreate disconnect set update updateMany upsert delete deleteMany"
	cases := []struct {
		name   string
		modes  []FieldMode
		parent ParentInput
		want   string
	}{
		{"visible", []FieldMode{ModeVisible}, ParentUpdate, all},
		{"internal", []FieldMode{ModeInternal}, ParentUpdate, all},
		{"hidden", []FieldMode{ModeHidden}, ParentCreate, ""},
		{"read-only", []FieldMode{ModeReadOnly}, ParentCreate, ""},
		{"immutable in create", []FieldMode{ModeImmutable}, ParentCreate, all},
		{"immutable in update", []FieldMode{ModeImmutable}, ParentUpdate, ""},
	}
	for _, level := range []NestedWriteLevel{NestedNone, NestedConnect, NestedWrite, ""} {
		for _, test := range cases {
			permission := RelationWriteRule{Modes: test.modes, Level: level}.Allowed(AudienceServer, test.parent)
			if got := strings.Join(permittedActions(permission), " "); got != test.want {
				t.Fatalf("%s at level %q: permitted %q, want %q", test.name, level, got, test.want)
			}
		}
	}
}

func TestRelationWriteRuleRefusalReasons(t *testing.T) {
	cases := []struct {
		rule     RelationWriteRule
		audience WriteAudience
		parent   ParentInput
		action   RelationWriteAction
		want     string
	}{
		{RelationWriteRule{Modes: []FieldMode{ModeHidden}}, AudienceServer, ParentCreate, RelationWriteCreate, "hidden relation is not writable"},
		{RelationWriteRule{Modes: []FieldMode{ModeReadOnly}}, AudienceServer, ParentCreate, RelationWriteConnect, "read-only relation is not writable"},
		{RelationWriteRule{Modes: []FieldMode{ModeImmutable}}, AudienceServer, ParentUpdate, RelationWriteConnect, "immutable relation is writable only during create"},
		{RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedNone}, AudienceClient, ParentCreate, RelationWriteConnect, "nested=none"},
		{RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedConnect}, AudienceClient, ParentUpdate, RelationWriteDelete, "nested=connect"},
		{RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedWrite}, AudienceClient, ParentUpdate, RelationWriteAction(99), "unknown nested relation action"},
	}
	for _, test := range cases {
		reason := test.rule.Allowed(test.audience, test.parent).Refusal(test.action)
		if !strings.Contains(reason, test.want) {
			t.Fatalf("%+v %v: refusal %q, want it to contain %q", test.rule, test.action, reason, test.want)
		}
	}
}

func TestRelationWriteActionVocabulary(t *testing.T) {
	names := []string{"create", "createMany", "connect", "connectOrCreate", "disconnect", "set", "update", "updateMany", "upsert", "delete", "deleteMany"}
	actions := RelationWriteActions()
	if len(actions) != len(names) {
		t.Fatalf("vocabulary has %d actions, want %d", len(actions), len(names))
	}
	for index, name := range names {
		action, ok := RelationWriteActionNamed(name)
		if !ok || action != actions[index] || action != RelationWriteAction(index+1) || action.GraphQLName() != name {
			t.Fatalf("action %q: got %v %v", name, action, ok)
		}
	}
	if _, ok := RelationWriteActionNamed("replace"); ok {
		t.Fatal("unknown action name was accepted")
	}
}

func TestDefaultNestedWriteLevel(t *testing.T) {
	cases := []struct {
		relation RelationFieldIR
		want     NestedWriteLevel
	}{
		{RelationFieldIR{Role: RelationSource, Kind: RelationBelongsTo}, NestedConnect},
		{RelationFieldIR{Role: RelationInverse, Kind: RelationHasMany}, NestedNone},
		{RelationFieldIR{Role: RelationInverse, Kind: RelationHasOne}, NestedNone},
		{RelationFieldIR{Role: RelationSource, Kind: RelationHasMany}, NestedNone},
	}
	for _, test := range cases {
		if got := DefaultNestedWriteLevel(test.relation); got != test.want {
			t.Fatalf("%+v: default %q, want %q", test.relation, got, test.want)
		}
	}
	for _, value := range []string{"none", "connect", "write"} {
		if level, ok := ParseNestedWriteLevel(value); !ok || string(level) != value {
			t.Fatalf("level %q did not parse", value)
		}
	}
	if _, ok := ParseNestedWriteLevel("Write"); ok {
		t.Fatal("level names are case-sensitive")
	}
}

func TestCanonicalContractCarriesTheResolvedNestedWriteLevel(t *testing.T) {
	contract := ContractIR{FormatVersion: ContractFormatVersion, GraphQLABIVersion: 5, Models: []ModelContractIR{{
		ModelID: "10000000000000000000000000000000",
		Fields:  []FieldContractIR{{FieldID: "12000000000000000000000000000000", Modes: []FieldMode{ModeVisible}, NestedWrites: NestedConnect}},
	}}}
	payload, err := CanonicalContract(contract)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"modes":["visible"],"nestedWrites":"connect"}`) {
		t.Fatalf("canonical contract lost the nested write level: %s", payload)
	}
	decoded, err := decodeCurrentContractCanonicalFraming(payload)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Models[0].Fields[0].NestedWrites != NestedConnect {
		t.Fatalf("decoded level = %q", decoded.Models[0].Fields[0].NestedWrites)
	}
}

func TestNestedWriteLevelConstantNamesTheGolemLevelConstants(t *testing.T) {
	for name, want := range map[string]NestedWriteLevel{"NestedNone": NestedNone, "NestedConnect": NestedConnect, "NestedWrite": NestedWrite} {
		if level, ok := NestedWriteLevelConstant(name); !ok || level != want {
			t.Fatalf("NestedWriteLevelConstant(%q) = %q, %v; want %q", name, level, ok, want)
		}
		if got := want.ConstantName(); got != name {
			t.Fatalf("%q.ConstantName() = %q, want %q", want, got, name)
		}
	}
	for _, name := range []string{"NestedRead", "nestedWrite", "write", ""} {
		if level, ok := NestedWriteLevelConstant(name); ok {
			t.Fatalf("NestedWriteLevelConstant(%q) = %q, want refusal", name, level)
		}
	}
}

func TestFieldContractRelationWriteRuleCarriesModesAndLevel(t *testing.T) {
	field := FieldContractIR{Modes: []FieldMode{ModeImmutable}, NestedWrites: NestedConnect}
	rule := field.RelationWriteRule()
	if rule.Level != NestedConnect || len(rule.Modes) != 1 || rule.Modes[0] != ModeImmutable {
		t.Fatalf("rule = %#v", rule)
	}
}

func TestUnevaluatedPermissionAndUnknownInputsRefuseEveryAction(t *testing.T) {
	rule := RelationWriteRule{Modes: []FieldMode{ModeVisible}, Level: NestedWrite}
	for name, permission := range map[string]RelationWritePermission{
		"zero value":       {},
		"zero audience":    rule.Allowed(0, ParentCreate),
		"unknown audience": rule.Allowed(AudienceServer+1, ParentUpdate),
		"zero parent":      rule.Allowed(AudienceServer, 0),
		"unknown parent":   rule.Allowed(AudienceClient, ParentUpdate+1),
	} {
		if permission.Any() {
			t.Fatalf("%s permits a nested write", name)
		}
		for _, action := range RelationWriteActions() {
			if permission.Refusal(action) == "" {
				t.Fatalf("%s gives %s no refusal", name, action.GraphQLName())
			}
		}
	}
}

func TestModelOffersRelationUpdatesOnlyWithoutOptimisticConcurrency(t *testing.T) {
	version := FieldID("f0000000000000000000000000000001")
	if !(ModelDeclIR{}).OffersRelationUpdates() {
		t.Error("an unversioned model must offer relation updates")
	}
	if (ModelDeclIR{OptimisticConcurrency: &version}).OffersRelationUpdates() {
		t.Error("a versioned model must not offer relation updates")
	}
}
