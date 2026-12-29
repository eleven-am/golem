package objecttypes

import (
	"context"
	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{}
type Principal struct{}

// User is a profile used to expose metadata and inspect how input values reach field resolvers.
type User struct {
	_ struct{} `golem:"model;id=object.User;table=users"`
	// ID identifies the user and keys batched field results.
	ID golem.UUID `db:"id" golem:"id=object.User.ID;pk;default=uuid"`
	// Name is the display name stored on the profile.
	Name string `db:"name"`
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "object_types")
	golem.Actor[Actor](schema)
	golem.Model[User](schema)
	golem.Providers(schema, golem.SQLite)
}
func (User) DefinePolicy(rules *golem.Rules[User], _ Actor) { rules.CanRead(golem.All[User]()) }

func (User) DefineGraphQL(schema *golem.GraphQLModel[User]) {
	golem.ComputedField(schema, "metadata", golem.GraphQLOutput[TransportMetadata]().NonNull(), User{}.Metadata)
	golem.ComputedField(schema, "inputState", golem.GraphQLOutput[InputView]().NonNull(), User{}.InputState)
	golem.BatchedComputedField(schema, "batchInputState", golem.GraphQLOutput[InputView]().NonNull(), Users.ID, LoadInputStates, 8)
}

// Metadata returns the transport metadata associated with a user result.
func (User) Metadata(ctx context.Context, _ golem.Row[User], args MetadataArgs) (TransportMetadata, error) {
	return Metadata(ctx, nil, args)
}

// HomeFeedPage describes a page of categorized home-feed entries and its position in the result.
type HomeFeedPage struct {
	// Page is the one-based number of this result page.
	Page int32
	// TotalPages counts pages in the complete feed result.
	TotalPages int32
	// TotalResults counts feed entries across all pages.
	TotalResults int32
	// Exhausted reports that the result has no further page.
	Exhausted bool
	// Results contains the categorized entries returned on this page.
	Results []HomeSegment
}

// HomeSegmentKind classifies how a home-feed entry was selected.
type HomeSegmentKind string

const (
	// HomeSegmentBasicPick identifies an entry from the standard selection.
	HomeSegmentBasicPick HomeSegmentKind = "basic-pick-wire"
	// HomeSegmentEditorPick identifies an entry chosen by an editor.
	HomeSegmentEditorPick HomeSegmentKind = "editor-pick-wire"
	// HomeSegmentRecommendation identifies an entry presented as a recommendation.
	HomeSegmentRecommendation HomeSegmentKind = "recommendation-wire"
)

func (HomeSegmentKind) GolemEnum() golem.EnumSpec[HomeSegmentKind] {
	return golem.DefineEnum(
		golem.EnumValue(HomeSegmentBasicPick, golem.GraphQLValue("BASIC_PICK")),
		golem.EnumValue(HomeSegmentEditorPick, golem.GraphQLValue("EDITOR_PICK")),
		golem.EnumValue(HomeSegmentRecommendation, golem.GraphQLValue("RECOMMENDATION")),
	)
}

// HomeSegment identifies a categorized entry and its position in the feed.
type HomeSegment struct {
	// Kind tells clients which category the entry belongs to.
	Kind HomeSegmentKind
	// Index gives the one-based position of the entry.
	Index int32
}

// HomeInput carries optional request settings for reading the home feed.
type HomeInput struct {
	// Range carries optional paging parameters for the feed request.
	Range *PageRange
}

// PageRange carries the paging request context for the home feed.
type PageRange struct {
	// Seed is the request seed carried through the paging input.
	Seed int32
}
type HomeArgs struct {
	// Input supplies the paging settings for the home-feed request.
	Input HomeInput
}
type MetadataArgs struct{}
type HomeListArgs struct {
	// Take is the requested number of home-feed pages.
	Take int32
}

// TransportMetadata describes the wire values and segment collections returned with metadata.
type TransportMetadata struct {
	// ID is an opaque identifier for the metadata record.
	ID string
	// Version is the exact integer revision of the metadata record.
	Version int64 `golem:"graphql=_version"`
	// Maybe contains an optional featured segment.
	Maybe *HomeSegment
	// Items lists segments in order and may contain empty positions.
	Items []*HomeSegment
	// Grid groups segments into rows, which may be empty.
	Grid [][]HomeSegment
}

func DefineGraphQL(schema *golem.GraphQLSchema) {
	golem.Query(schema, "homeFeed", HomeFeed)
	golem.Output[HomeFeedPage](schema, "HomeFeedPage", golem.ObjectFieldMaxItems("Results", 25))
	golem.Output[HomeSegment](schema, "HomeSegment")
	golem.Input[HomeInput](schema, "HomeInput")
	golem.Input[PageRange](schema, "PageRange")
	golem.Output[TransportMetadata](schema, "TransportMetadata", golem.ObjectFieldMaxItems("Items", 2), golem.ObjectFieldMaxItems("Grid", 2, 3))
	golem.Query(schema, "transportMetadata", Metadata)
	golem.Query(schema, "homeFeedList", HomeFeedList, golem.MaxItems(2))
	golem.Input[PatchInput](schema, "PatchInput")
	golem.Input[PatchChild](schema, "PatchChild")
	golem.Input[PlaybackTarget](schema, "PlaybackTarget", golem.InputOneOf())
	golem.Output[InputView](schema, "InputView", golem.ObjectFieldMaxItems("ValueStates", 4))
	golem.Query(schema, "inputState", InputState)
	golem.Mutation(schema, "choosePlayback", ChoosePlayback)
}

// Metadata returns opaque identity, revision and segment collections for transport clients.
func Metadata(context.Context, *Caller[Principal], MetadataArgs) (TransportMetadata, error) {
	segment := HomeSegment{Kind: HomeSegmentBasicPick, Index: 4}
	return TransportMetadata{ID: "opaque-id", Version: 9007199254740993, Items: []*HomeSegment{nil, &segment}, Grid: [][]HomeSegment{{segment}, {}}}, nil
}

// HomeFeedList returns a bounded collection of home-feed pages.
// Take is application-owned and intentionally does not narrow MaxItems. The
// HTTP acceptance test verifies that cost accounting uses the declared bound.
func HomeFeedList(ctx context.Context, caller *Caller[Principal], _ HomeListArgs) ([]HomeFeedPage, error) {
	page, err := HomeFeed(ctx, caller, HomeArgs{})
	return []HomeFeedPage{page, page}, err
}

// HomeFeed returns the page and segment categories for a home-feed request.
func HomeFeed(_ context.Context, _ *Caller[Principal], args HomeArgs) (HomeFeedPage, error) {
	var seed int32
	if args.Input.Range != nil {
		seed = args.Input.Range.Seed
	}
	_ = seed // The generated HTTP acceptance probe observes the nested input.
	// Frames' exhausted page with one basic pick uses the one-based index 1.
	return HomeFeedPage{Page: 1, TotalPages: 1, TotalResults: 1, Exhausted: true, Results: []HomeSegment{{Kind: HomeSegmentBasicPick, Index: 1}}}, nil
}

// PatchChild carries the nested part of a presence-aware patch.
type PatchChild struct {
	// Note is the optional note inside the nested patch, with explicit null preserved.
	Note golem.InputValue[string]
}

// PatchInput carries optional changes and preserves the difference between omission and explicit null.
type PatchInput struct {
	// Note supplies replacement text, explicit null, or no change.
	Note golem.InputValue[string]
	// Count supplies a replacement count while distinguishing omission from explicit null.
	Count golem.InputValue[int16]
	// Child supplies the nested patch without dropping its presence state.
	Child golem.InputValue[PatchChild]
	// Values carries a list whose presence and individual null entries are preserved.
	Values golem.InputValue[[]golem.InputValue[string]]
	// Document carries a JSON value, with omitted and explicit null requests kept distinct.
	Document golem.InputValue[golem.JSON[any]]
}
type InputStateArgs struct {
	// Patch contains the fields whose presence will be reported.
	Patch PatchInput
	// Tag is a top-level value whose presence is reported separately from the patch.
	Tag golem.InputValue[string]
}

// InputView reports how a patch and its arguments reached the resolver.
type InputView struct {
	// NoteState reports whether note was omitted, null, or supplied.
	NoteState string
	// Note contains the supplied note text when present.
	Note string
	// CountState reports whether count was omitted, null, or supplied.
	CountState string
	// Count contains the submitted count when present.
	Count int32
	// TagState reports whether the top-level tag was omitted, null, or supplied.
	TagState string
	// ChildState reports whether the nested patch was omitted, null, or supplied.
	ChildState string
	// ChildNoteState reports the presence of the note inside the nested patch.
	ChildNoteState string
	// ValuesState reports whether the list itself was omitted, null, or supplied.
	ValuesState string
	// ValueStates reports the presence of each list entry in request order.
	ValueStates []string
	// DocumentState reports whether the JSON document was omitted, null, or supplied.
	DocumentState string
	// Document contains the encoded JSON that reached the resolver.
	Document string
}

// PlaybackTarget identifies exactly one resource to play.
type PlaybackTarget struct {
	// VideoID identifies a video selected directly for playback.
	VideoID golem.InputValue[golem.UUID] `golem:"graphql=videoId"`
	// MediaID identifies a media item selected directly for playback.
	MediaID golem.InputValue[golem.UUID] `golem:"graphql=mediaId"`
	// PlaylistID identifies the playlist selected for playback.
	PlaylistID golem.InputValue[golem.UUID] `golem:"graphql=playlistId"`
	// PlaylistVideoID identifies the selected video entry in a playlist.
	PlaylistVideoID golem.InputValue[golem.UUID] `golem:"graphql=playlistVideoId"`
	// PlayQueueItemID identifies the selected item in the playback queue.
	PlayQueueItemID golem.InputValue[golem.UUID] `golem:"graphql=playQueueItemId"`
}
type PlaybackArgs struct {
	// Target supplies the single resource to play.
	Target PlaybackTarget
}

var InputChoiceCalls int

func valueState[T any](value golem.InputValue[T]) string {
	if !value.IsSet() {
		return "omitted"
	}
	if value.IsNull() {
		return "null"
	}
	return "value"
}
func describeInput(args InputStateArgs) InputView {
	note, _ := args.Patch.Note.Get()
	count, _ := args.Patch.Count.Get()
	view := InputView{NoteState: valueState(args.Patch.Note), Note: note, CountState: valueState(args.Patch.Count), Count: int32(count), TagState: valueState(args.Tag), ChildState: valueState(args.Patch.Child), ChildNoteState: "omitted", ValuesState: valueState(args.Patch.Values)}
	view.DocumentState = valueState(args.Patch.Document)
	if document, present := args.Patch.Document.Get(); present {
		view.Document = string(document.Bytes())
	}
	if child, present := args.Patch.Child.Get(); present {
		view.ChildNoteState = valueState(child.Note)
	}
	if values, present := args.Patch.Values.Get(); present {
		for _, value := range values {
			view.ValueStates = append(view.ValueStates, valueState(value))
		}
	}
	return view
}

// InputState reports which top-level and nested patch values the caller supplied.
func InputState(_ context.Context, _ *Caller[Principal], args InputStateArgs) (InputView, error) {
	return describeInput(args), nil
}

// InputState reports the presence of the patch arguments supplied to an individual user field.
func (User) InputState(_ context.Context, _ golem.Row[User], args InputStateArgs) (InputView, error) {
	return describeInput(args), nil
}

// LoadInputStates reports patch argument presence for each requested user identifier.
func LoadInputStates(_ context.Context, keys []golem.UUID, args InputStateArgs) (map[golem.UUID]InputView, error) {
	result := make(map[golem.UUID]InputView, len(keys))
	for _, key := range keys {
		result[key] = describeInput(args)
	}
	return result, nil
}

// ChoosePlayback returns the input key for the single selected playback target.
func ChoosePlayback(_ context.Context, _ *Caller[Principal], args PlaybackArgs) (string, error) {
	InputChoiceCalls++
	for _, choice := range []struct {
		name  string
		value golem.InputValue[golem.UUID]
	}{{"videoId", args.Target.VideoID}, {"mediaId", args.Target.MediaID}, {"playlistId", args.Target.PlaylistID}, {"playlistVideoId", args.Target.PlaylistVideoID}, {"playQueueItemId", args.Target.PlayQueueItemID}} {
		if _, present := choice.value.Get(); present {
			return choice.name, nil
		}
	}
	return "invalid", nil
}
