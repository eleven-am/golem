package kernel

import (
	"context"

	"github.com/eleven-am/golem/go/golem"
)

// Account owns a collection of notes.
type Account struct {
	_ struct{} `golem:"model;id=example.kernel.Account;table=accounts"`
	_ struct{} `golem:"unique=uq_accounts_handle(handle)"`

	// ID identifies the owning account.
	ID golem.UUID `db:"id" golem:"id=example.kernel.Account.ID;pk;default=uuid"`
	// Handle is the unique account name.
	Handle string `db:"handle" golem:"type=varchar(40)"`
	// Notes are the entries owned by this account.
	Notes []Note `db:"-" golem:"relation=has_many;fields=id;references=owner_id"`
}

// Note is a titled entry in an account’s notebook.
type Note struct {
	_ struct{} `golem:"model;id=example.kernel.Note;table=notes"`
	_ struct{} `golem:"index=idx_notes_owner(owner_id,id)"`

	// ID identifies the note.
	ID golem.UUID `db:"id" golem:"id=example.kernel.Note.ID;pk;default=uuid"`
	// OwnerID identifies the account that owns the note.
	OwnerID golem.UUID `db:"owner_id" golem:"immutable"`
	// Title is the note heading.
	Title string `db:"title" golem:"type=varchar(160)"`
	// Archived indicates whether the note is archived.
	Archived bool `db:"archived" golem:"default=false"`
	// Owner is the account that owns the note.
	Owner *Account `db:"-" golem:"relation=belongs_to;fields=owner_id;references=id"`
}

func (Note) GolemModel() golem.ModelSpec[Note] {
	return golem.DefineModel(
		golem.GraphQL[Note](golem.GraphQLHookOwned(Notes.OwnerID)),
		golem.Subscriptions[Note](),
		golem.RelationOptions(Notes.Owner).OnDelete(golem.Cascade),
	)
}

func (Note) BeforeCreate(ctx context.Context, request *NoteCreateRequest) error {
	return golem.SetCreate(request, Notes.OwnerID, golem.ActorFrom[Actor](ctx).AccountID)
}

func (Account) DefinePolicy(rules *golem.Rules[Account], actor Actor) {
	rules.CanRead(Accounts.ID.Eq(actor.AccountID))
}

func (Note) DefinePolicy(rules *golem.Rules[Note], actor Actor) {
	owned := Notes.OwnerID.Eq(actor.AccountID)
	rules.CanRead(owned)
	rules.CanCreate(owned)
	rules.CanDelete(owned)
	golem.Within(rules, ArchiveNotes).CanUpdateFields(owned, Notes.Archived)
	golem.Within(rules, RetitleNote).CanUpdateFields(owned, Notes.Title)
	golem.Within(rules, CountActiveNotes).CanCount(Notes.Archived.Eq(false))
}

type ArchiveNotesArgs struct {
	// Title matches notes whose heading should be archived.
	Title string `golem:"graphql=title"`
}

func DefineGraphQL(graphql *golem.GraphQLSchema) {
	golem.Mutation(graphql, "archiveNotes", ArchiveNotes)
}

// ArchiveNotes archives the caller’s notes that match a title and returns the number updated.
func ArchiveNotes(ctx context.Context, caller *Caller[Principal], arguments ArchiveNotesArgs) (int64, error) {
	return caller.Notes.UpdateMany(ctx, Notes.Title.Eq(arguments.Title), Notes.UpdateMany(Notes.Archived.Set(true)))
}

type RetitleNoteArgs struct {
	ID    golem.UUID
	Title string
}

func DefineOperations(operations *golem.Operations) {
	golem.TxOperation(operations, "retitleNote", RetitleNote)
	golem.TxOperation(operations, "countActiveNotes", CountActiveNotes)
}

func RetitleNote(ctx context.Context, tx *CallerTx[Principal], arguments RetitleNoteArgs) (string, error) {
	updated, err := tx.Notes.Update(ctx, Notes.ByID.Value(arguments.ID), Notes.Update(Notes.Title.Set(arguments.Title)), Notes.Select(Notes.Title))
	if err != nil {
		return "", err
	}
	title, _ := golem.Value(updated, Notes.Title).Get()
	return title, nil
}

func CountActiveNotes(ctx context.Context, tx *CallerTx[Principal], _ struct{}) (int64, error) {
	return tx.Notes.Count(ctx)
}
