package runnotequery_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"trip2g/internal/appreq"
	"trip2g/internal/case/runnotequery"
	"trip2g/internal/graph/model"
	"trip2g/internal/usertoken"
)

func scopedCtx(readPatterns ...string) context.Context {
	req := &appreq.Request{WebhookScoped: true, WebhookReadPatterns: readPatterns}
	return appreq.NewContext(context.Background(), req)
}

func TestAllNotesStaysWithinScopedTokenReadPatterns(t *testing.T) {
	nvs := rowsVault(t)
	env := rowsEnv(nvs, &usertoken.Data{})

	res, err := runnotequery.Resolve(scopedCtx("queries/**", "blog/a.md"), env, model.NoteQueryInput{Query: "queries/all.md"})
	require.NoError(t, err)
	payload, ok := res.(*model.NoteQueryPayload)
	require.True(t, ok, "%#v", res)

	require.JSONEq(t, `[{"version_id":11}]`, string(payload.Result.(json.RawMessage)),
		"a scoped token's all_notes sees only the notes its read patterns cover")
	require.Equal(t, []string{"/blog/a"}, rowNotePaths(t, payload))
}

func TestAllNotesKeepsReadableForUnscopedViewers(t *testing.T) {
	nvs := rowsVault(t)

	guest := runRows(t, rowsEnv(nvs, nil), model.NoteQueryInput{Query: "queries/all.md"})
	require.JSONEq(t, `[{"version_id":11},{"version_id":12},{"version_id":13}]`,
		string(guest.Result.(json.RawMessage)))
}
