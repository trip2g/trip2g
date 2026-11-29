package graph

import (
	"context"
	"html/template"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"trip2g/internal/appreq"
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
	values := authCtx(token, nil)
	req, err := appreq.FromCtx(values)
	require.NoError(t, err)
	req.Env = env
	ctx := &cancelableAuthCtx{Context: base, values: values}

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

func linkedFrom(note *appmodel.NoteView, permalinks ...string) *appmodel.NoteView {
	note.InLinks = map[string]struct{}{}
	for _, permalink := range permalinks {
		note.InLinks[permalink] = struct{}{}
	}
	return note
}

func subscribeWithBacklinks(t *testing.T, token *usertoken.Data) (context.Context, []model.NoteChangeItem) {
	t.Helper()

	bus := notebus.New(&logger.DummyLogger{})
	env := &memberViewsEnv{
		noteChangesLeakEnv: noteChangesLeakEnv{
			bus: bus,
			nvs: aclNvs(
				linkedFrom(noteWithContent(1, 11, "a/target.md", "target draft"), "/a/linker.md", "/a/draftonly.md"),
				noteWithContent(2, 21, "a/linker.md", "linker draft secret"),
				noteWithContent(3, 31, "a/draftonly.md", "never released linker"),
			),
		},
		token: token,
		live: aclNvs(
			linkedFrom(noteWithContent(1, 10, "a/target.md", "target released"), "/a/linker.md", "/a/draftonly.md"),
			noteWithContent(2, 20, "a/linker.md", "linker released"),
		),
	}
	r := &subscriptionResolver{&Resolver{DefaultEnv: env}}

	base, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	values := authCtx(token, nil)
	req, err := appreq.FromCtx(values)
	require.NoError(t, err)
	req.Env = env
	ctx := &cancelableAuthCtx{Context: base, values: values}

	ch, err := r.NoteChanges(ctx, model.NoteChangesFilter{IncludePatterns: []string{"**"}})
	require.NoError(t, err)

	bus.Publish(notebus.Batch{Changes: []notebus.Change{{PathID: 1, Path: "a/target.md", Event: "update"}}})

	select {
	case payload := <-ch:
		return ctx, payload.Changes
	case <-time.After(time.Second):
		t.Fatal("no event")
		return nil, nil
	}
}

func backlinkContents(t *testing.T, ctx context.Context, items []model.NoteChangeItem) map[string]string {
	t.Helper()

	target := upsertNoteViews(items)["a/target.md"]
	require.NotNil(t, target)

	links, err := (&noteViewResolver{&Resolver{}}).InLinks(ctx, target)
	require.NoError(t, err)

	out := map[string]string{}
	for _, link := range links {
		out[link.Path] = string(link.Content)
	}
	return out
}

func TestNoteChangesBacklinksGiveAMemberTheReleasedVersionOnly(t *testing.T) {
	ctx, items := subscribeWithBacklinks(t, &usertoken.Data{ID: 5, Role: "user"})

	require.Equal(t, map[string]string{"a/linker.md": "linker released"}, backlinkContents(t, ctx, items))
}

func TestNoteChangesBacklinksGiveAnAdminTheLatestVersion(t *testing.T) {
	ctx, items := subscribeWithBacklinks(t, &usertoken.Data{ID: 1, Role: "admin"})

	require.Equal(t, map[string]string{
		"a/linker.md":    "linker draft secret",
		"a/draftonly.md": "never released linker",
	}, backlinkContents(t, ctx, items))
}

type selectorsEnv struct {
	memberViewsEnv
}

func (e *selectorsEnv) PreviousLatestNoteHTML(_ int64) (template.HTML, bool) {
	return "<p>same</p><p>old draft</p>", true
}

func changedSelectorsFor(t *testing.T, token *usertoken.Data, showDrafts bool) []string {
	t.Helper()

	note := noteWithContent(1, 11, "a/target.md", "draft")
	note.HTML = "<p>same</p><p>new draft</p>"
	live := noteWithContent(1, 10, "a/target.md", "released")
	live.HTML = "<p>same</p><p>old draft</p>"

	bus := notebus.New(&logger.DummyLogger{})
	env := &selectorsEnv{memberViewsEnv{
		noteChangesLeakEnv: noteChangesLeakEnv{bus: bus, nvs: aclNvs(note)},
		token:              token,
		live:               aclNvs(live),
		showDrafts:         showDrafts,
	}}
	r := &Resolver{DefaultEnv: env}

	base, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	values := authCtx(token, nil)
	req, err := appreq.FromCtx(values)
	require.NoError(t, err)
	req.Env = env
	ctx := &cancelableAuthCtx{Context: base, values: values}

	ch, err := (&subscriptionResolver{r}).NoteChanges(ctx, model.NoteChangesFilter{IncludePatterns: []string{"**"}})
	require.NoError(t, err)

	bus.Publish(notebus.Batch{Changes: []notebus.Change{{PathID: 1, Path: "a/target.md", Event: "update"}}})

	var payload *model.NoteChangesSubscriptionPayload
	select {
	case payload = <-ch:
	case <-time.After(time.Second):
		t.Fatal("no event")
	}

	ev, ok := payload.Changes[0].(model.NoteUpsertEvent)
	require.True(t, ok)

	selectors, err := (&noteUpsertEventResolver{r}).ChangedHTMLSelectors(ctx, &ev)
	require.NoError(t, err)
	return selectors
}

func TestNoteChangesGiveAMemberNoChangedSelectorsFromADraft(t *testing.T) {
	require.Nil(t, changedSelectorsFor(t, &usertoken.Data{ID: 5, Role: "user"}, false))
}

func TestNoteChangesGiveAMemberChangedSelectorsWhenTheSiteShowsDrafts(t *testing.T) {
	require.NotEmpty(t, changedSelectorsFor(t, &usertoken.Data{ID: 5, Role: "user"}, true))
}

func TestNoteChangesGiveAnAdminChangedSelectors(t *testing.T) {
	require.NotEmpty(t, changedSelectorsFor(t, &usertoken.Data{ID: 1, Role: "admin"}, false))
}
