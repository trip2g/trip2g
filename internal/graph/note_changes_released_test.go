package graph

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"trip2g/internal/graph/model"
	"trip2g/internal/logger"
	appmodel "trip2g/internal/model"
	"trip2g/internal/notebus"
	"trip2g/internal/usertoken"
)

type memberViewsEnv struct {
	noteChangesLeakEnv
	token      *usertoken.Data
	live       *appmodel.NoteViews
	showDrafts bool
}

func (e *memberViewsEnv) CurrentUserToken(_ context.Context) (*usertoken.Data, error) {
	return e.token, nil
}

func (e *memberViewsEnv) LiveNoteViews() *appmodel.NoteViews { return e.live }

func (e *memberViewsEnv) SiteConfig(_ context.Context) appmodel.SiteConfig {
	return appmodel.SiteConfig{ShowDraftVersions: e.showDrafts}
}

func noteWithContent(pathID, versionID int64, path, content string) *appmodel.NoteView {
	note := aclNote(pathID, path, "/"+path, "a")
	note.VersionID = versionID
	note.Title = content
	note.Content = []byte(content)
	return note
}

func receiveNoteChanges(t *testing.T, token *usertoken.Data, showDrafts bool, changes ...notebus.Change) []model.NoteChangeItem {
	t.Helper()

	bus := notebus.New(&logger.DummyLogger{})
	env := &memberViewsEnv{
		noteChangesLeakEnv: noteChangesLeakEnv{
			bus: bus,
			nvs: aclNvs(
				noteWithContent(1, 11, "a/released.md", "draft secret"),
				noteWithContent(2, 21, "a/unreleased.md", "never released"),
			),
		},
		token:      token,
		live:       aclNvs(noteWithContent(1, 10, "a/released.md", "released text")),
		showDrafts: showDrafts,
	}
	r := &subscriptionResolver{&Resolver{DefaultEnv: env}}

	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &cancelableAuthCtx{Context: base, values: authCtx(token, nil)}

	ch, err := r.NoteChanges(ctx, model.NoteChangesFilter{IncludePatterns: []string{"**"}})
	require.NoError(t, err)

	bus.Publish(notebus.Batch{Changes: changes})

	select {
	case payload := <-ch:
		return payload.Changes
	case <-time.After(300 * time.Millisecond):
		return nil
	}
}

func upsertNoteViews(items []model.NoteChangeItem) map[string]*appmodel.NoteView {
	out := map[string]*appmodel.NoteView{}
	for _, item := range items {
		if ev, ok := item.(model.NoteUpsertEvent); ok {
			out[ev.Path] = ev.NoteView
		}
	}
	return out
}

func TestNoteChangesGiveAMemberTheReleasedVersionOnly(t *testing.T) {
	member := &usertoken.Data{ID: 5, Role: "user"}

	items := receiveNoteChanges(t, member, false,
		notebus.Change{PathID: 1, Path: "a/released.md", Event: "update"},
		notebus.Change{PathID: 2, Path: "a/unreleased.md", Event: "create"},
	)

	views := upsertNoteViews(items)
	require.Len(t, views, 1, "a note with no released version is not announced to a member")
	require.Equal(t, "released text", string(views["a/released.md"].Content))
	require.Equal(t, int64(10), views["a/released.md"].VersionID)
}

func TestNoteChangesGiveAMemberDraftsWhenTheSiteShowsDrafts(t *testing.T) {
	member := &usertoken.Data{ID: 5, Role: "user"}

	items := receiveNoteChanges(t, member, true, notebus.Change{PathID: 1, Path: "a/released.md", Event: "update"})

	require.Equal(t, "draft secret", string(upsertNoteViews(items)["a/released.md"].Content))
}

func TestNoteChangesGiveAnAdminTheLatestVersion(t *testing.T) {
	admin := &usertoken.Data{ID: 1, Role: "admin"}

	items := receiveNoteChanges(t, admin, false,
		notebus.Change{PathID: 1, Path: "a/released.md", Event: "update"},
		notebus.Change{PathID: 2, Path: "a/unreleased.md", Event: "create"},
	)

	views := upsertNoteViews(items)
	require.Equal(t, "draft secret", string(views["a/released.md"].Content))
	require.Equal(t, "never released", string(views["a/unreleased.md"].Content))
}
