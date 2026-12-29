package customscalar

import (
	"time"

	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{}

// Record demonstrates the scalar types supported by the fixture.
type Record struct {
	_ struct{} `golem:"model;id=customscalar.Record;table=scalar_records"`

	// ID identifies the record.
	ID golem.UUID `db:"id" golem:"pk"`
	// Payload holds arbitrary JSON associated with the record.
	Payload golem.JSON[any] `db:"payload" golem:"type=json"`
	// Count stores the recorded count.
	Count int64 `db:"count"`
	// CreatedAt records when the record was created.
	CreatedAt time.Time `db:"created_at"`
	// DeletedAt records optional deletion time.
	DeletedAt *time.Time `db:"deleted_at"`
}

func (Record) DefinePolicy(rules *golem.Rules[Record], _ Actor) {
	rules.CanRead(golem.All[Record]())
	rules.CanCreate(golem.All[Record]())
	rules.CanUpdate(golem.All[Record]())
	rules.CanDelete(golem.All[Record]())
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "custom_scalar_cli")
	golem.Actor[Actor](schema)
	golem.Model[Record](schema)
	golem.Providers(schema, golem.SQLite)
}
