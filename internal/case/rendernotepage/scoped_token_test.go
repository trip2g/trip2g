package rendernotepage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"trip2g/internal/appreq"
	"trip2g/internal/case/rendernotepage"
	"trip2g/internal/db"
	"trip2g/internal/logger"
	"trip2g/internal/model"
)

func TestResolve_ScopedTokenIsJudgedByItsReadScope(t *testing.T) {
	note := &model.NoteView{
		Path:          "boards/task.md",
		Title:         "Task",
		PathID:        3,
		VersionID:     300,
		Content:       []byte("# Task"),
		HTML:          "<h1>Task</h1>",
		Permalink:     "/boards/task",
		InLinks:       map[string]struct{}{},
		RawMeta:       map[string]interface{}{},
		Assets:        map[string]struct{}{},
		AssetReplaces: map[string]*model.NoteAssetReplace{},
	}
	nvs := &model.NoteViews{
		Map:     map[string]*model.NoteView{"/boards/task": note},
		List:    []*model.NoteView{note},
		Version: "live",
	}

	for _, inScope := range []bool{true, false} {
		env := &EnvMock{
			ReaderMovesActiveFunc: func() bool { return false },
			LoggerFunc:            func() logger.Logger { return &logger.DummyLogger{} },
			SiteConfigFunc:        func(context.Context) model.SiteConfig { return model.SiteConfig{} },
			SiteTitleTemplateFunc: func() string { return "%s" },
			LiveNoteViewsFunc:     func() *model.NoteViews { return nvs },
			LatestNoteViewsFunc:   func() *model.NoteViews { return nvs },
			CanReadNoteFunc:       func(context.Context, *model.NoteView) (bool, error) { return inScope, nil },
			GetTelegramPostLinksByNoteVersionIDFunc: func(context.Context, db.GetTelegramPostLinksByNoteVersionIDParams) ([]db.GetTelegramPostLinksByNoteVersionIDRow, error) {
				return nil, nil
			},
			ListActiveOffersBySubgraphNamesFunc: func(context.Context, []string) ([]db.Offer, error) {
				return nil, nil
			},
		}

		req := &appreq.Request{WebhookScoped: true, WebhookReadPatterns: []string{"boards/**"}}
		ctx := appreq.NewContext(context.Background(), req)

		resp, err := rendernotepage.Resolve(ctx, env, rendernotepage.Request{Path: "/boards/task"})
		if inScope {
			require.NoError(t, err, "a scoped token reads a private note its read patterns cover")
			require.Equal(t, note, resp.Note)
		} else {
			require.ErrorIs(t, err, rendernotepage.ErrNotFound, "a private note outside the read patterns does not exist for the token")
			require.Nil(t, resp.Note)
		}
	}
}
