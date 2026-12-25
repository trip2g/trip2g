package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"trip2g/internal/graph/model"
)

func TestAtomicSyncLiveImageBelongsToTheSelectedRelease(t *testing.T) {
	s := newSyncStore(t)
	first, release := s.publishOriginalImage(t)
	id := s.pushPage(t, secondPage, true)
	require.False(t, s.uploadImage(t, id, "draft", true))
	updated := s.commitSync(t)
	require.Len(t, updated, 1)
	second := updated[0].ID
	require.NotEqual(t, first, second)

	t.Run("reload with a newer draft", func(t *testing.T) {
		_, err := s.app.PrepareLiveNotes(t.Context())
		require.NoError(t, err)
		s.requireLiveImage(t, first, "original")
	})

	s.publishPage(t, "second")
	s.requireLiveImage(t, second, "draft")
	s.restoreRelease(t, release)
	latest := s.app.LatestNoteViews().GetByVersionID(second)
	require.NotNil(t, latest)
	require.NotNil(t, latest.AssetReplaces["image.png"])
	require.Equal(t, sha256Hex("draft"), latest.AssetReplaces["image.png"].Hash)
	s.requireLiveImage(t, first, "original")
}

func TestAtomicSyncImageOnlyChangeCreatesANewVersion(t *testing.T) {
	s := newSyncStore(t)
	first, release := s.publishOriginalImage(t)
	require.False(t, s.uploadImage(t, first, "replacement", true))
	s.commitSync(t)

	views := s.app.LatestNoteViews()
	require.Len(t, views.List, 1)
	latest := views.List[0]
	assert.NotEqual(t, first, latest.VersionID, "a different image needs a different version")
	require.NotNil(t, latest.AssetReplaces["image.png"])
	assert.Equal(t, sha256Hex("replacement"), latest.AssetReplaces["image.png"].Hash)
	hash, err := s.app.LatestNoteContentHash(t.Context(), "page.md")
	require.NoError(t, err)
	require.Equal(t, contentHash(firstPage), hash)

	original, err := s.app.NoteAssetsByVersionID(t.Context(), first)
	require.NoError(t, err)
	require.Len(t, original, 1)
	assert.Equal(t, sha256Hex("original"), original[0].NoteAsset.Sha256Hash, "historical attachment")
	s.publishPage(t, "second")
	t.Run("new release", func(t *testing.T) {
		s.requireLiveImage(t, latest.VersionID, "replacement")
	})
	s.restoreRelease(t, release)
	s.requireLiveImage(t, first, "original")
}

func TestAtomicSyncPendingPushIsNotReleasable(t *testing.T) {
	s := newSyncStore(t)
	first, _ := s.publishOriginalImage(t)
	s.pushPage(t, secondPage, true)
	assert.NotNil(t, s.app.LatestNoteViews().GetByVersionID(first), "latest before commit")
	s.publishPage(t, "while pending")
	s.requireLiveImage(t, first, "original")
}

const syncHideMutation = `mutation($input: HideNotesInput!) {
	result: hideNotes(input: $input) {
		__typename ... on ErrorPayload { message }
		... on HideNotesPayload { success hashMismatches { path actualHash } }
	}
}`

func TestAtomicSyncHideKeepsTheReleasedPageAfterReload(t *testing.T) {
	s := newSyncStore(t)
	first, _ := s.publishOriginalImage(t)
	input := model.HideNotesInput{Paths: []string{"page.md"}, Notes: []model.HideNoteInput{}}
	result := s.syncMutation(t, syncHideMutation, input, "")
	require.True(t, result.Success)
	require.Empty(t, result.HashMismatches)
	s.commitSync(t)
	require.Empty(t, s.app.LatestNoteViews().List)
	_, err := s.app.PrepareLiveNotes(t.Context())
	require.NoError(t, err)
	s.requireLiveImage(t, first, "original")
}

func TestAtomicSyncRejectedPathLeavesBothNotesUnchanged(t *testing.T) {
	base := model.PushNotesInput{Updates: []model.PushNoteInput{{Path: "a.md", Content: "A"}, {Path: "b.md", Content: "B"}}}
	stale := contentHash("old B")
	pending := true
	changes := model.PushNotesInput{
		SkipCommit: &pending,
		Updates:    []model.PushNoteInput{{Path: "a.md", Content: "changed"}, {Path: "b.md", Content: "changed", ExpectedHash: &stale}},
	}
	hides := model.HideNotesInput{Paths: []string{}, Notes: []model.HideNoteInput{{Path: "a.md"}, {Path: "b.md", ExpectedHash: &stale}}}
	for _, tc := range []struct {
		name, mutation string
		input          any
	}{
		{"push", syncPushMutation, changes},
		{"hide", syncHideMutation, hides},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSyncStore(t)
			initial := s.syncMutation(t, syncPushMutation, base, "")
			require.Len(t, initial.Updated, 2)
			result := s.syncMutation(t, tc.mutation, tc.input, "")
			require.Equal(t, []model.NoteHashMismatch{{Path: "b.md", ActualHash: contentHash("B")}}, result.HashMismatches)
			if tc.mutation == syncPushMutation {
				require.ElementsMatch(t, []syncVersion{{Path: "a.md"}, {Path: "b.md"}}, result.Notes)
				assert.Empty(t, result.Updated, "a rejected batch must not report any updates")
			}
			checkBase := func(stage string) {
				t.Helper()
				for _, before := range initial.Updated {
					assert.NotNil(t, s.app.LatestNoteViews().GetByVersionID(before.ID), "%s: %s", stage, before.Path)
				}
				for _, note := range base.Updates {
					hash, err := s.app.LatestNoteContentHash(t.Context(), note.Path)
					require.NoError(t, err)
					assert.Equal(t, contentHash(note.Content), hash, "%s: %s", stage, note.Path)
				}
			}
			checkBase("after rejection")
			assert.Empty(t, s.commitSync(t), "a later commit must not publish the rejected batch")
			checkBase("after commit")
		})
	}
}
