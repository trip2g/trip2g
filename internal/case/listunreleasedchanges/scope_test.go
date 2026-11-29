package listunreleasedchanges_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"trip2g/internal/appreq"
	"trip2g/internal/case/listunreleasedchanges"
	"trip2g/internal/db"
	"trip2g/internal/graph/model"
	appmodel "trip2g/internal/model"
)

func TestResolve_ScopedTokenIsRefused(t *testing.T) {
	env := &EnvMock{
		AllLiveNotesFunc: func(ctx context.Context) ([]db.AllLiveNotesRow, error) {
			return []db.AllLiveNotesRow{liveNote(2, 20, "private/b.md", "old secret")}, nil
		},
		LatestNoteViewsFunc: func() *appmodel.NoteViews {
			return makeNoteViews(latestNote(1, 10, "boards/a.md", "board"), latestNote(2, 21, "private/b.md", "new secret"))
		},
	}

	req := &appreq.Request{WebhookScoped: true, WebhookReadPatterns: []string{"boards/**"}}
	ctx := appreq.NewContext(context.Background(), req)

	changes, err := listunreleasedchanges.Resolve(ctx, env, model.NoteChangesFilter{IncludePatterns: []string{"**"}})
	require.ErrorIs(t, err, appreq.ErrScopedToken)
	require.Nil(t, changes)
}
