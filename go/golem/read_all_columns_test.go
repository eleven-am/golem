package golem

import (
	"errors"
	"slices"
	"testing"
)

func TestAllColumnsExceptPreservesTheOriginalAndComposesWithRelations(t *testing.T) {
	comments := GeneratedAllColumns[readComment](readComments.ID, readComments.Body, readComments.Live)
	posts := GeneratedAllColumns[readPost](readPosts.ID, readPosts.Title, readPosts.Body)
	request, err := FreezeFindMany(readPostDescriptor, Select(
		posts.Except(readPosts.Body), readPosts.Comments.Select(comments.Except(readComments.Body)),
	))
	if err != nil {
		t.Fatal(err)
	}
	selection := request.Selection()
	fieldIDs := func(fields []FrozenReadSelection) []FieldID {
		ids := make([]FieldID, 0, len(fields))
		for _, field := range fields {
			ids = append(ids, field.FieldID())
		}
		return ids
	}
	if got := fieldIDs(selection); !slices.Equal(got, []FieldID{readPostID, readPostTitle, readPostComments}) {
		t.Fatalf("parent selection = %v", got)
	}
	child, ok := selection[2].Request()
	if !ok || !slices.Equal(fieldIDs(child.Selection()), []FieldID{readCommentID, readCommentLive}) {
		t.Fatalf("child selection = %#v", child.Selection())
	}
	original, err := FreezeFindMany(readPostDescriptor, Select[readPost](posts))
	if err != nil || !slices.Equal(fieldIDs(original.Selection()), []FieldID{readPostID, readPostTitle, readPostBody}) {
		t.Fatalf("original selection = %v, %v", fieldIDs(original.Selection()), err)
	}
}

func TestAllColumnsRejectsInvalidExclusionsAndDuplicateSelections(t *testing.T) {
	all := GeneratedAllColumns[readPost](readPosts.ID, readPosts.Title)
	for _, projection := range []Projection[readPost]{
		Select[readPost](all.Except(readPosts.Payload)),
		Select[readPost](all.Except(readPosts.Title, readPosts.Title)),
		Select[readPost](all, readPosts.Title),
	} {
		_, err := FreezeFindMany(readPostDescriptor, projection)
		var failure *Error
		if !errors.As(err, &failure) || failure.Code != CodeBadUserInput {
			t.Fatalf("projection error = %v, want bad user input", err)
		}
	}
}
