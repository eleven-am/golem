package golem

import (
	"bytes"
	"testing"
)

func TestSeekAfterPreservesTypedValuesThroughHookReplay(t *testing.T) {
	request, err := FreezeFindMany(readPostDescriptor,
		OrderBy(readPosts.Title.Desc(), readPosts.ID.Asc()),
		SeekAfter(SeekValue(readPosts.Title, "boundary"), SeekValue(readPosts.ID, UUID{15: 7})),
		Take[readPost](3),
		Select[readPost](readPosts.ID),
	)
	if err != nil {
		t.Fatal(err)
	}
	boundary, present := request.Seek()
	if !present {
		t.Fatal("seek boundary was omitted")
	}
	options, err := thawReadOptions[readPost](request, false)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := FreezeFindMany(readPostDescriptor, options...)
	if err != nil {
		t.Fatal(err)
	}
	got, present := replayed.Seek()
	if !present || !bytes.Equal(got.CanonicalBytes(), boundary.CanonicalBytes()) {
		t.Fatal("hook replay lost the seek boundary")
	}
	if _, present := replayed.Cursor(); present {
		t.Fatal("value seek became a selector cursor")
	}
}

func TestSeekAfterAcceptsAnExplicitNullableBoundary(t *testing.T) {
	request, err := FreezeFindMany(readPostDescriptor,
		OrderBy(readPosts.Body.Asc(), readPosts.ID.Asc()),
		SeekAfter(SeekNull(readPosts.Body), SeekValue(readPosts.ID, UUID{15: 7})),
		Take[readPost](2),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, present := request.Seek(); !present {
		t.Fatal("nullable seek boundary was omitted")
	}
}

func TestSeekAfterRejectsAmbiguousPagination(t *testing.T) {
	cursor := GeneratedUniqueSelectorValue[readPost](readPostModel, readPostKey, GeneratedSelectorComponent(readPostID, UUID{15: 7}))
	for name, options := range map[string][]ReadOption[readPost]{
		"cursor":        {testReadCursor(cursor)},
		"skip":          {testReadSkip[readPost](0)},
		"negative take": {Take[readPost](-2)},
		"distinct":      {Distinct[readPost](readPosts.ID)},
	} {
		t.Run(name, func(t *testing.T) {
			options = append(options, SeekAfter(SeekValue(readPosts.ID, UUID{15: 7})))
			if _, err := FreezeFindMany(readPostDescriptor, options...); err == nil {
				t.Fatal("ambiguous seek request was accepted")
			}
		})
	}
}

func TestSeekAfterRejectsRepeatedFieldsAndNonReadOperations(t *testing.T) {
	if _, err := FreezeFindMany(readPostDescriptor, SeekAfter(SeekValue(readPosts.ID, UUID{15: 7}), SeekValue(readPosts.ID, UUID{15: 8}))); err == nil {
		t.Fatal("repeated boundary field was accepted")
	}
	if _, err := FreezeCount(readPostDescriptor, SeekAfter(SeekValue(readPosts.ID, UUID{15: 7}))); err == nil {
		t.Fatal("count accepted a seek boundary")
	}
}

func TestSeekAfterRejectsEmptyAndUninitializedComponents(t *testing.T) {
	for name, option := range map[string]ReadOption[readPost]{
		"empty":         SeekAfter[readPost](),
		"uninitialized": SeekAfter(SeekComponent[readPost]{}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := FreezeFindMany(readPostDescriptor, option); err == nil {
				t.Fatal("invalid boundary was accepted")
			}
		})
	}
}

func TestSeekAfterSurvivesRuntimeReconstructionAndRejectsHydration(t *testing.T) {
	original, err := FreezeFindMany(readPostDescriptor, SeekAfter(SeekValue(readPosts.ID, UUID{15: 7})))
	if err != nil {
		t.Fatal(err)
	}
	boundary, _ := original.Seek()
	rebuilt, err := RuntimeFreezeReadRequest(RuntimeReadRequestInput{Operation: ReadFindMany, Model: readPostModel, Seek: &boundary})
	if err != nil {
		t.Fatal(err)
	}
	actual, present := rebuilt.Seek()
	if !present || !bytes.Equal(actual.CanonicalBytes(), boundary.CanonicalBytes()) {
		t.Fatal("runtime reconstruction lost seek")
	}
	identity, err := RuntimeNewRowIdentity([]FieldID{readPostID}, []RuntimeReadCell{RuntimePresentReadCell(readPostID, UUID{15: 1}, nil)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RuntimeIdentityHydrationRequest(original, []RuntimeRowIdentity{identity}); err == nil {
		t.Fatal("identity hydration accepted a seek window")
	}
}
