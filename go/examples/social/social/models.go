// Package social is a complete Golem application authored only through the
// public API. The zz_golem_*.gen.go files beside this source are generated.
// Its Actor holds the caller's capability set from
// github.com/eleven-am/golem/go/identity/isis/capability.
package social

import (
	"time"

	"github.com/eleven-am/golem/go/golem"
)

type PostMetadata struct {
	Language string `json:"language"`
	Pinned   bool   `json:"pinned"`
}

// Visibility classifies a post by its intended audience.
type Visibility string

const (
	// VisibilityPublic marks a post intended for a general audience.
	VisibilityPublic Visibility = "PUBLIC"
	// VisibilityFollowers marks a post intended for the author’s followers.
	VisibilityFollowers Visibility = "FOLLOWERS"
	// VisibilityPrivate marks a post intended for personal use.
	VisibilityPrivate Visibility = "PRIVATE"
)

func (Visibility) GolemEnum() golem.EnumSpec[Visibility] {
	return golem.DefineEnum(
		golem.EnumValue(VisibilityPublic),
		golem.EnumValue(VisibilityFollowers),
		golem.EnumValue(VisibilityPrivate),
	)
}

// User represents an account in the social feed.
type User struct {
	_ struct{} `golem:"model;id=example.social.User;table=users;graphql=User"`
	_ struct{} `golem:"unique=uq_users_handle(handle)"`
	_ struct{} `golem:"index=idx_users_created(created_at,id)"`

	// ID identifies the user.
	ID golem.UUID `db:"id" golem:"id=example.social.User.ID;pk;default=uuid"`
	// Handle is the unique name shown in the feed.
	Handle string `db:"handle" golem:"type=varchar(40)"`
	// Email is the email address associated with the account.
	Email string `db:"email" golem:"type=varchar(255)"`
	// CreatedAt records when the account was created.
	CreatedAt time.Time `db:"created_at" golem:"default=now;readonly"`
	Sessions  []Session `db:"-" golem:"relation=has_many;fields=id;references=user_id;hidden"`
	// Posts are the posts written by this user.
	Posts []Post `db:"-" golem:"relation=has_many;fields=id;references=author_id;nested=none"`
	// Comments are the comments written by this user.
	Comments []Comment `db:"-" golem:"relation=has_many;fields=id;references=author_id;nested=none"`
}

func (User) GolemModel() golem.ModelSpec[User] {
	return golem.DefineModel(
		golem.GraphQL[User](golem.GraphQLPageSizes(25, 100)),
	)
}

type Session struct {
	_ struct{} `golem:"model;id=example.social.Session;table=sessions;graphql=Session"`
	_ struct{} `golem:"unique=uq_sessions_token_hash(token_hash)"`
	_ struct{} `golem:"index=idx_sessions_user_expires(user_id,expires_at)"`

	ID        golem.UUID `db:"id" golem:"id=example.social.Session.ID;pk;default=uuid"`
	UserID    golem.UUID `db:"user_id"`
	TokenHash []byte     `db:"token_hash"`
	ExpiresAt time.Time  `db:"expires_at"`
	CreatedAt time.Time  `db:"created_at" golem:"default=now;readonly"`
	User      *User      `db:"-" golem:"relation=belongs_to;fields=user_id;references=id;nested=connect"`
}

func (Session) GolemModel() golem.ModelSpec[Session] {
	return golem.DefineModel(
		golem.GraphQL[Session](golem.GraphQLHidden()),
		golem.Subscriptions[Session](),
		golem.RelationOptions(Sessions.User).OnDelete(golem.Cascade),
	)
}

// Post is an entry in an author’s feed.
type Post struct {
	_ struct{} `golem:"model;id=example.social.Post;table=posts;graphql=Post"`
	_ struct{} `golem:"index=idx_posts_feed(published,created_at,id)"`
	_ struct{} `golem:"index=idx_posts_author_created(author_id,created_at,id)"`

	// ID identifies the post.
	ID golem.UUID `db:"id" golem:"id=example.social.Post.ID;pk;default=uuid"`
	// AuthorID identifies the author.
	AuthorID golem.UUID `db:"author_id" golem:"immutable"`
	// Title is the headline shown in the feed.
	Title string `db:"title" golem:"type=varchar(160)"`
	// Body contains the full post text.
	Body string `db:"body"`
	// Published reports whether the post has been published.
	Published bool `db:"published" golem:"default=false"`
	// Reactions counts reactions recorded for the post.
	Reactions int16 `db:"reactions" golem:"default=0"`
	// Priority sets the post’s relative priority.
	Priority int32 `db:"priority" golem:"default=0"`
	// Views counts recorded views.
	Views int64 `db:"views" golem:"default=0"`
	// Momentum stores the post’s momentum score.
	Momentum float32 `db:"momentum" golem:"default=0"`
	// Rating stores the post’s rating score.
	Rating float64 `db:"rating" golem:"default=0"`
	// Budget records the exact budget attached to the post.
	Budget golem.Decimal `db:"budget" golem:"default=0.00"`
	// LiveDate records the scheduled live date.
	LiveDate golem.Date `db:"live_date"`
	// LiveTime records the scheduled live time.
	LiveTime golem.Time `db:"live_time"`
	// Metadata contains additional post attributes, including language and pin state.
	Metadata golem.JSON[PostMetadata] `db:"metadata" golem:"type=json"`
	// Visibility records the intended audience of the post.
	Visibility Visibility `db:"visibility" golem:"default=PUBLIC"`
	// Topics lists the topics assigned to the post.
	Topics golem.List[string] `db:"topics"`
	// CreatedAt records when the post was created.
	CreatedAt time.Time `db:"created_at" golem:"default=now;readonly"`
	// UpdatedAt records the last update.
	UpdatedAt time.Time `db:"updated_at" golem:"updated;readonly"`
	// Author is the user who wrote the post.
	Author *User `db:"-" golem:"relation=belongs_to;fields=author_id;references=id;immutable;nested=connect"`
	// Comments are the comments attached to the post.
	Comments []Comment `db:"-" golem:"relation=has_many;fields=id;references=post_id;nested=write"`
	// PostTags links this post to its tags.
	PostTags []PostTag `db:"-" golem:"relation=has_many;fields=id;references=post_id;nested=none"`
}

func (Post) GolemModel() golem.ModelSpec[Post] {
	return golem.DefineModel(
		golem.ScopedReads[Post](),
		golem.Analytics[Post](
			golem.AnalyticsDimensions(Posts.AuthorID, Posts.Published, Posts.Visibility),
			golem.AnalyticsMeasures(Posts.ID, Posts.Views, Posts.Rating, Posts.Budget),
			golem.AnalyticsRelationDimensions(
				golem.NamedRelationDimension("authorHandle", golem.Via(Posts.Author, golem.DimensionField(Users.Handle))),
			),
			golem.AnalyticsLimits[Post](100, 10_000),
		),
		golem.GraphQL[Post](
			golem.GraphQLOperations(
				golem.GraphQLFindOne, golem.GraphQLFindMany,
				golem.GraphQLCreate, golem.GraphQLUpdate, golem.GraphQLUpsert,
				golem.GraphQLDelete, golem.GraphQLUpdateMany, golem.GraphQLDeleteMany,
				golem.GraphQLAggregate, golem.GraphQLGroupBy, golem.GraphQLRelationGroupBy,
			),
			golem.GraphQLHookOwned(Posts.AuthorID),
		),
		golem.Subscriptions[Post](),
		golem.RelationOptions(Posts.Author).OnDelete(golem.Cascade),
	)
}

// Comment is a reply to a post or another comment.
type Comment struct {
	_ struct{} `golem:"model;id=example.social.Comment;table=comments;graphql=Comment"`
	_ struct{} `golem:"index=idx_comments_post_parent_created(post_id,parent_id,created_at,id)"`

	// ID identifies the comment.
	ID golem.UUID `db:"id" golem:"id=example.social.Comment.ID;pk;default=uuid"`
	// PostID identifies the post under discussion.
	PostID golem.UUID `db:"post_id"`
	// AuthorID identifies the author of the comment.
	AuthorID golem.UUID `db:"author_id"`
	// ParentID identifies the parent comment when this is a reply.
	ParentID golem.Null[golem.UUID] `db:"parent_id"`
	// Body contains the text of the comment.
	Body string `db:"body"`
	// CreatedAt records when the comment was written.
	CreatedAt time.Time `db:"created_at" golem:"default=now;readonly"`
	// Post is the post under discussion.
	Post *Post `db:"-" golem:"relation=belongs_to;fields=post_id;references=id;nested=connect"`
	// Author is the user who wrote the comment.
	Author *User `db:"-" golem:"relation=belongs_to;fields=author_id;references=id;nested=connect"`
	// Parent is the comment this reply addresses.
	Parent *Comment `db:"-" golem:"relation=belongs_to;name=CommentTree;fields=parent_id;references=id;nested=connect"`
	// Replies are the direct replies to this comment.
	Replies []Comment `db:"-" golem:"relation=has_many;name=CommentTree;fields=id;references=parent_id;nested=none"`
}

func (Comment) GolemModel() golem.ModelSpec[Comment] {
	return golem.DefineModel(
		golem.Subscriptions[Comment](),
		golem.RelationOptions(Comments.Post).OnDelete(golem.Cascade),
		golem.RelationOptions(Comments.Author).OnDelete(golem.Cascade),
		golem.RelationOptions(Comments.Parent).OnDelete(golem.Cascade),
	)
}

// Tag labels posts with a topic.
type Tag struct {
	_ struct{} `golem:"model;id=example.social.Tag;table=tags;graphql=Tag"`
	_ struct{} `golem:"unique=uq_tags_name(name)"`

	// ID identifies the tag.
	ID golem.UUID `db:"id" golem:"id=example.social.Tag.ID;pk;default=uuid"`
	// Name is the unique topic label.
	Name string `db:"name" golem:"type=varchar(64)"`
	// PostTags links this tag to the posts that use it.
	PostTags []PostTag `db:"-" golem:"relation=has_many;fields=name;references=tag_name;nested=none"`
}

// PostTag associates a post with a tag.
type PostTag struct {
	_ struct{} `golem:"model;id=example.social.PostTag;table=post_tags;graphql=PostTag"`
	_ struct{} `golem:"primary=pk_post_tags(post_id,tag_name)"`
	_ struct{} `golem:"index=idx_post_tags_tag_post(tag_name,post_id)"`

	// PostID identifies the tagged post.
	PostID golem.UUID `db:"post_id"`
	// TagName is the name of the assigned tag.
	TagName string `db:"tag_name" golem:"type=varchar(64)"`
	// Post is the tagged post.
	Post *Post `db:"-" golem:"relation=belongs_to;fields=post_id;references=id;nested=connect"`
	// Tag is the label assigned to the post.
	Tag *Tag `db:"-" golem:"relation=belongs_to;fields=tag_name;references=name;nested=connect"`
}

func (PostTag) GolemModel() golem.ModelSpec[PostTag] {
	return golem.DefineModel(
		golem.Subscriptions[PostTag](),
		golem.RelationOptions(PostTags.Post).OnDelete(golem.Cascade),
		golem.RelationOptions(PostTags.Tag).OnDelete(golem.Cascade),
	)
}

// VersionedNote is a note whose updates are guarded by a version.
type VersionedNote struct {
	_ struct{} `golem:"model;id=example.social.VersionedNote;table=versioned_notes;graphql=VersionedNote"`

	// ID identifies the note.
	ID golem.UUID `db:"id" golem:"id=example.social.VersionedNote.ID;pk;default=uuid"`
	// Body contains the note’s text.
	Body string `db:"body" golem:"id=example.social.VersionedNote.Body"`
	// Version advances with edits and lets clients detect stale writes.
	Version int64 `db:"version" golem:"id=example.social.VersionedNote.Version"`
}

func (VersionedNote) GolemModel() golem.ModelSpec[VersionedNote] {
	return golem.DefineModel(
		golem.OptimisticConcurrency(VersionedNotes.Version),
		golem.GraphQL[VersionedNote](
			golem.GraphQLOperations(
				golem.GraphQLFindOne, golem.GraphQLFindMany,
				golem.GraphQLCreate, golem.GraphQLUpdate, golem.GraphQLUpsert, golem.GraphQLDelete,
			),
		),
	)
}
