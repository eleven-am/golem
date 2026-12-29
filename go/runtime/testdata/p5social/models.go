package p5social

import golem "github.com/eleven-am/golem/go/golem"

// User is a social profile that can author posts and comments and participate in friendships.
type User struct {
	_ struct{} `golem:"model;id=p5social.User;table=users;graphql=User"`

	// ID identifies the social profile.
	ID golem.UUID `db:"id" golem:"id=p5social.User.ID;pk"`
	// Name is the display name of the profile.
	Name string `db:"name" golem:"type=varchar(120)"`
	// Posts lists entries authored by this user.
	Posts []Post `db:"-" golem:"relation=has_many;fields=id;references=author_id"`
	// Comments lists comments authored by this user.
	Comments []Comment `db:"-" golem:"relation=has_many;fields=id;references=author_id"`
	// FriendshipsFrom lists directed friendships that originate at this user.
	FriendshipsFrom []Friendship `db:"-" golem:"relation=has_many;name=Origin;fields=id;references=user_id"`
	// FriendshipsTo lists directed friendships that name this user as their destination.
	FriendshipsTo []Friendship `db:"-" golem:"relation=has_many;name=Destination;fields=id;references=friend_id"`
}

// Post is a feed entry that can receive comments and be associated with topic tags.
type Post struct {
	_ struct{} `golem:"model;id=p5social.Post;table=posts;graphql=Post"`
	_ struct{} `golem:"index=idx_posts_author_title(author_id,title)"`

	// ID identifies the feed entry.
	ID golem.UUID `db:"id" golem:"id=p5social.Post.ID;pk"`
	// AuthorID identifies the user who wrote the post.
	AuthorID golem.UUID `db:"author_id"`
	// Title is the heading displayed for the post.
	Title string `db:"title" golem:"type=varchar(160)"`
	// Author is the profile that wrote the post.
	Author *User `db:"-" golem:"relation=belongs_to;fields=author_id;references=id"`
	// Comments lists comments attached to the post.
	Comments []Comment `db:"-" golem:"relation=has_many;fields=id;references=post_id"`
	// PostTags lists the links between the post and its topic tags.
	PostTags []PostTag `db:"-" golem:"relation=has_many;fields=id;references=post_id"`
}

func (Post) GolemModel() golem.ModelSpec[Post] {
	return golem.DefineModel(
		golem.ScopedReads[Post](),
		golem.Analytics[Post](
			golem.AnalyticsRelationDimensions(
				golem.NamedRelationDimension("authorName", golem.Via(Posts.Author, golem.DimensionField(Users.Name))),
			),
			golem.AnalyticsLimits[Post](100, 10_000),
		),
		golem.GraphQL[Post](
			golem.GraphQLOperations(
				golem.GraphQLFindOne,
				golem.GraphQLFindMany,
				golem.GraphQLCreate,
				golem.GraphQLUpdate,
				golem.GraphQLUpsert,
				golem.GraphQLDelete,
				golem.GraphQLUpdateMany,
				golem.GraphQLDeleteMany,
				golem.GraphQLAggregate,
				golem.GraphQLGroupBy,
				golem.GraphQLRelationGroupBy,
			),
		),
	)
}

// Comment is a discussion message on a post that may reply to another comment.
type Comment struct {
	_ struct{} `golem:"model;id=p5social.Comment;table=comments;graphql=Comment"`
	_ struct{} `golem:"index=idx_comments_post_parent(post_id,parent_id)"`

	// ID identifies the discussion message.
	ID golem.UUID `db:"id" golem:"id=p5social.Comment.ID;pk"`
	// PostID identifies the post under discussion.
	PostID golem.UUID `db:"post_id"`
	// AuthorID identifies the user who wrote the comment.
	AuthorID golem.UUID `db:"author_id"`
	// ParentID identifies the comment being answered, if this is a reply.
	ParentID golem.Null[golem.UUID] `db:"parent_id"`
	// Body contains the text of the comment.
	Body string `db:"body" golem:"type=varchar(240)"`
	// Post is the feed entry under discussion.
	Post *Post `db:"-" golem:"relation=belongs_to;fields=post_id;references=id"`
	// Author is the profile that wrote the comment.
	Author *User `db:"-" golem:"relation=belongs_to;fields=author_id;references=id"`
	// ReplyTo links to the parent comment when this message is a reply.
	ReplyTo *Comment `db:"-" golem:"relation=belongs_to;name=ReplyTree;fields=parent_id;references=id"`
	// Replies lists messages that directly answer this comment.
	Replies []Comment `db:"-" golem:"relation=has_many;name=ReplyTree;fields=id;references=parent_id"`
}

// Friendship is a directed connection from one social profile to another.
type Friendship struct {
	_ struct{} `golem:"model;id=p5social.Friendship;table=friendships;graphql=Friendship"`
	_ struct{} `golem:"primary=pk_friendships(user_id,friend_id)"`

	// UserID identifies the profile at the origin of the connection.
	UserID golem.UUID `db:"user_id"`
	// FriendID identifies the profile at the destination of the connection.
	FriendID golem.UUID `db:"friend_id"`
	// User is the profile at the origin of the friendship.
	User *User `db:"-" golem:"relation=belongs_to;name=Origin;fields=user_id;references=id"`
	// Friend is the profile at the destination of the friendship.
	Friend *User `db:"-" golem:"relation=belongs_to;name=Destination;fields=friend_id;references=id"`
}

// Tag names a topic that can be associated with posts.
type Tag struct {
	_ struct{} `golem:"model;id=p5social.Tag;table=tags;graphql=Tag"`
	_ struct{} `golem:"unique=uq_tags_name(name)"`

	// ID identifies the topic tag.
	ID golem.UUID `db:"id" golem:"id=p5social.Tag.ID;pk"`
	// Name is the unique topic label used to attach the tag to a post.
	Name string `db:"name" golem:"type=varchar(64)"`
	// PostTags lists post links that use this topic label.
	PostTags []PostTag `db:"-" golem:"relation=has_many;fields=name;references=tag_name"`
}

// PostTag associates a post with a topic tag by its unique name.
type PostTag struct {
	_ struct{} `golem:"model;id=p5social.PostTag;table=post_tags;graphql=PostTag"`
	_ struct{} `golem:"primary=pk_post_tags(post_id,tag_name)"`

	// PostID identifies the tagged feed entry.
	PostID golem.UUID `db:"post_id"`
	// TagName is the unique name of the attached topic.
	TagName string `db:"tag_name" golem:"type=varchar(64)"`
	// Post is the feed entry associated with this tag.
	Post *Post `db:"-" golem:"relation=belongs_to;fields=post_id;references=id"`
	// Tag is the topic attached to the post.
	Tag *Tag `db:"-" golem:"relation=belongs_to;fields=tag_name;references=name"`
}

func (PostTag) GolemModel() golem.ModelSpec[PostTag] {
	return golem.DefineModel(
		golem.Analytics[PostTag](golem.AnalyticsLimits[PostTag](100, 10_000)),
	)
}
