package policy

import "github.com/eleven-am/golem/go/golem"

type Actor struct {
	UserID        golem.UUID
	Authenticated bool
}

// Author is a contributor whose articles can be listed with their author profile.
type Author struct {
	_ struct{} `golem:"model;id=example.kit.Author;table=authors"`

	// ID identifies the author in article records.
	ID golem.UUID `db:"id" golem:"id=example.kit.Author.ID;pk"`
	// Name is the author name displayed to readers.
	Name string `db:"name" golem:"type=varchar(64)"`
	// Verified reports whether the author has a verified profile.
	Verified bool `db:"verified" golem:"default=false"`
	// Listed marks the profile as visible to authenticated readers.
	Listed bool `db:"listed" golem:"default=false"`
	// Articles links to the records credited to this author.
	Articles []Article `db:"-" golem:"relation=has_many;fields=id;references=author_id"`
}

// Article is an editorial record with separately controlled publication and draft fields.
type Article struct {
	_ struct{} `golem:"model;id=example.kit.Article;table=articles"`

	// ID identifies the article and links its comments.
	ID golem.UUID `db:"id" golem:"id=example.kit.Article.ID;pk"`
	// OwnerID identifies the account that owns the article and may read its draft.
	OwnerID golem.UUID `db:"owner_id"`
	// AuthorID identifies the credited author when one has been assigned.
	AuthorID golem.Null[golem.UUID] `db:"author_id"`
	// Public makes the article eligible for authenticated readers beyond its owner.
	Public bool `db:"public" golem:"default=false"`
	// Views counts recorded views of the article.
	Views int64 `db:"views" golem:"default=0"`
	// Title is the heading displayed for the article.
	Title string `db:"title" golem:"type=varchar(160)"`
	// Draft is the unpublished text reserved for the article owner.
	Draft string `db:"draft"`
	// Notes contains editorial notes whose visibility depends on the credited author.
	Notes string `db:"notes"`
	// Summary is an overview whose visibility depends on comment approval.
	Summary string `db:"summary"`
	// Secret holds confidential article data that callers cannot read.
	Secret string `db:"secret"`
	// Author links to the visible profile of the credited contributor, when available.
	Author *Author `db:"-" golem:"relation=belongs_to;fields=author_id;references=id"`
	// Comments lists the discussion records attached to the article.
	Comments []Comment `db:"-" golem:"relation=has_many;fields=id;references=article_id"`
}

// Comment is a discussion entry attached to an article with a moderation status.
type Comment struct {
	_ struct{} `golem:"model;id=example.kit.Comment;table=comments"`

	// ID identifies the discussion entry.
	ID golem.UUID `db:"id" golem:"id=example.kit.Comment.ID;pk"`
	// ArticleID identifies the article under discussion.
	ArticleID golem.UUID `db:"article_id"`
	// Body contains the text submitted for the discussion entry.
	Body string `db:"body"`
	// Approved records whether the entry has passed moderation.
	Approved bool `db:"approved" golem:"default=false"`
	// Article links to the editorial record under discussion.
	Article *Article `db:"-" golem:"relation=belongs_to;fields=article_id;references=id"`
}

// RaceNote is a notebook entry whose edits use optimistic concurrency.
type RaceNote struct {
	_ struct{} `golem:"model;id=example.kit.RaceNote;table=race_notes"`

	// ID identifies the notebook entry across edits.
	ID golem.UUID `db:"id" golem:"id=example.kit.RaceNote.ID;pk"`
	// Title is the current heading of the notebook entry.
	Title string `db:"title" golem:"id=example.kit.RaceNote.Title;type=varchar(160)"`
	// Version identifies the revision expected by a conditional update.
	Version int64 `db:"version" golem:"id=example.kit.RaceNote.Version"`
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "golem_policy_kit_gate")
	golem.Actor[Actor](schema)
	golem.Model[Author](schema)
	golem.Model[Article](schema)
	golem.Model[Comment](schema)
	golem.Model[RaceNote](schema)
	golem.Providers(schema, golem.SQLite, golem.PostgreSQL)
}

func (Article) GolemModel() golem.ModelSpec[Article] {
	return golem.DefineModel(
		golem.ScopedReads[Article](),
		golem.Analytics[Article](
			golem.AnalyticsDimensions(Articles.Public),
			golem.AnalyticsMeasures(Articles.Views),
			golem.AnalyticsRelationDimensions(
				golem.NamedRelationDimension("authorName", golem.Via(Articles.Author, golem.DimensionField(Authors.Name))),
			),
		),
	)
}

func (RaceNote) GolemModel() golem.ModelSpec[RaceNote] {
	return golem.DefineModel(
		golem.OptimisticConcurrency(RaceNotes.Version),
		golem.Subscriptions[RaceNote](),
		golem.GraphQL[RaceNote](golem.GraphQLOperations(
			golem.GraphQLFindOne,
			golem.GraphQLCreate,
			golem.GraphQLUpdate,
		)),
	)
}
