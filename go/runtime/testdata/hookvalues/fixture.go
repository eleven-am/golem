package hookvalues

import (
	"context"
	"sync"
	"time"

	golem "github.com/eleven-am/golem/go/golem"
)

type Principal struct{}

type Actor struct{}

// Kind identifies the enum values recorded by mutation hooks.
type Kind string

const (
	// KindAlpha is the starting state used in create requests.
	KindAlpha Kind = "alpha"
	// KindOmega is the replacement state used in update requests.
	KindOmega Kind = "omega"
)

func (Kind) GolemEnum() golem.EnumSpec[Kind] {
	return golem.DefineEnum(golem.EnumValue(KindAlpha), golem.EnumValue(KindOmega))
}

// Owner groups entries that may be written through a nested mutation.
type Owner struct {
	_ struct{} `golem:"model;id=hookvalues.Owner;table=owners;graphql=Owner"`

	// ID identifies the owner and links its entries.
	ID golem.UUID `db:"id" golem:"id=hookvalues.Owner.ID;pk"`
	// Name is the owner label stored with the record.
	Name string `db:"name" golem:"type=varchar(120)"`
	// Entries are the records linked to this owner.
	Entries []Entry `db:"-" golem:"relation=has_many;fields=id;references=owner_id"`
}

func (Owner) GolemModel() golem.ModelSpec[Owner] {
	return golem.DefineModel(
		golem.GraphQL[Owner](golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLCreate, golem.GraphQLUpdate)),
	)
}

// Entry carries the typed values observed by the create and update hooks.
type Entry struct {
	_ struct{} `golem:"model;id=hookvalues.Entry;table=entries;graphql=Entry"`

	// ID uniquely identifies this entry.
	ID golem.UUID `db:"id" golem:"id=hookvalues.Entry.ID;pk"`
	// OwnerID identifies the linked owner when the entry has one.
	OwnerID golem.Null[golem.UUID] `db:"owner_id"`
	// Text stores the entry text supplied by a mutation.
	Text string `db:"text" golem:"type=varchar(120)"`
	// Flag stores the Boolean value recorded by the mutation hook.
	Flag bool `db:"flag"`
	// Small stores the signed 16-bit input value.
	Small int16 `db:"small"`
	// Integer stores the signed 32-bit input value.
	Integer int32 `db:"integer_value"`
	// Big stores a signed 64-bit value without rounding large integers.
	Big int64 `db:"big_value"`
	// Single stores the single-precision floating-point value.
	Single float32 `db:"single_value"`
	// Double stores the double-precision floating-point value.
	Double float64 `db:"double_value"`
	// Amount stores an exact decimal with up to four fractional digits.
	Amount golem.Decimal `db:"amount" golem:"type=decimal(18,4)"`
	// Ref stores the UUID value separately from the entry key and owner link.
	Ref golem.UUID `db:"ref"`
	// Day stores a calendar date without a time of day.
	Day golem.Date `db:"day"`
	// Clock stores a time of day without a calendar date.
	Clock golem.Time `db:"clock"`
	// Instant stores the timestamp supplied by the mutation.
	Instant time.Time `db:"instant"`
	// Payload stores the binary content of the entry.
	Payload []byte `db:"payload"`
	// State stores the current kind recorded by the hook.
	State Kind `db:"state"`
	// Tags stores the ordered list of text labels supplied to the mutation.
	Tags golem.List[string] `db:"tags"`
	// States stores the ordered list of recorded kinds.
	States golem.List[Kind] `db:"states"`
	// Nick stores an optional nickname and can be cleared to null.
	Nick golem.Null[string] `db:"nick" golem:"type=varchar(120)"`
	// Rank stores an optional integer that can be adjusted by a mutation.
	Rank golem.Null[int64] `db:"rank"`
	// Owner is the related record when this entry has an owner identifier.
	Owner *Owner `db:"-" golem:"relation=belongs_to;fields=owner_id;references=id"`
}

func (Entry) GolemModel() golem.ModelSpec[Entry] {
	return golem.DefineModel(
		golem.GraphQL[Entry](golem.GraphQLOperations(golem.GraphQLFindOne, golem.GraphQLCreate, golem.GraphQLUpdate)),
	)
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "hook_values")
	golem.NestedWrites(schema, golem.NestedWrite)
	golem.Actor[Actor](schema)
	golem.Model[Owner](schema)
	golem.Model[Entry](schema)
	golem.Providers(schema, golem.SQLite, golem.PostgreSQL)
}

func (Owner) DefinePolicy(rules *golem.Rules[Owner], _ Actor) {
	rules.CanRead(golem.All[Owner]())
	rules.CanCreate(golem.All[Owner]())
	rules.CanUpdate(golem.All[Owner]())
}

func (Entry) DefinePolicy(rules *golem.Rules[Entry], _ Actor) {
	rules.CanRead(golem.All[Entry]())
	rules.CanCreate(golem.All[Entry]())
	rules.CanUpdate(golem.All[Entry]())
}

type Observation struct {
	Hook      string
	Field     golem.FieldID
	Operation golem.MutationFieldOperation
	Value     any
	HasValue  bool
}

var (
	observationLock sync.Mutex
	observations    []Observation
)

func ResetObservations() {
	observationLock.Lock()
	defer observationLock.Unlock()
	observations = nil
}

func Observations() []Observation {
	observationLock.Lock()
	defer observationLock.Unlock()
	return append([]Observation(nil), observations...)
}

func recordInput(hook string, input golem.FrozenMutationInput) {
	observationLock.Lock()
	defer observationLock.Unlock()
	for _, field := range input.Fields() {
		value, present := field.Value()
		observations = append(observations, Observation{Hook: hook, Field: field.FieldID(), Operation: field.Operation(), Value: value, HasValue: present})
	}
}

func (Entry) BeforeCreate(_ context.Context, request *EntryCreateRequest) error {
	frozen, err := golem.RuntimeFreezeCreateInput(request.Input())
	if err != nil {
		return err
	}
	recordInput("entry.create", frozen)
	return nil
}

func (Entry) BeforeUpdate(_ context.Context, request *EntryUpdateRequest) error {
	frozen, err := golem.RuntimeFreezeUpdateInput(request.Input())
	if err != nil {
		return err
	}
	recordInput("entry.update", frozen)
	return nil
}
