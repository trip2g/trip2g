package mcp

import (
	"context"
	"encoding/json"
	"html/template"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"trip2g/internal/model"
)

// shareScopeEnv serves one note to a federated peer; the peer's subgraph grant
// is the only thing that decides whether it is read.
type shareScopeEnv struct {
	fedGQLEnv
	note *model.NoteView
}

func (e *shareScopeEnv) LatestNoteViews() *model.NoteViews {
	views := model.NewNoteViews()
	views.RegisterNote(e.note)
	return views
}

func TestSharedFrontmatterFollowsTheFederationGrant(t *testing.T) {
	tests := []struct {
		name    string
		granted []string
		wantErr bool
	}{
		{name: "granted subgraph reads it", granted: []string{"team"}},
		{name: "other subgraph is refused", granted: []string{"public"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := &shareScopeEnv{note: &model.NoteView{
				Path:          "tasks/plan.md",
				PathID:        7,
				Title:         "Plan",
				Headings:      model.NoteViewHeadings{{Text: "Steps", Level: 1, ID: "steps"}},
				HTML:          template.HTML(`<div data-header="Steps" data-level="1"><h1>Steps</h1><p>plan body</p></div>`),
				SubgraphNames: []string{"team"},
				RawMeta: map[string]interface{}{
					"share_frontmatter": []interface{}{"status"},
					"status":            "open",
				},
			}}
			ctx := contextWithFederationAuth(context.Background(), federationAuth{KID: "peer", AllowedSubgraphs: tt.granted})

			handlers := map[string]func(context.Context, Env, any, json.RawMessage) Response{
				"note_html": handleNoteHTML,
				"expand":    handleExpand,
			}
			for tool, handle := range handlers {
				args := `{"path":"tasks/plan.md","toc_path":["Steps"],"frontmatter":true}`
				resp := handle(ctx, env, 1, json.RawMessage(args))

				if tt.wantErr {
					require.NotNil(t, resp.Error, tool)
					require.Equal(t, "Note not found", resp.Error.Message, tool)
					require.Nil(t, resp.Result, tool)
					continue
				}
				require.Nil(t, resp.Error, tool)
				result := resp.Result.(CallToolResult)
				encoded, err := json.Marshal(result.StructuredContent)
				require.NoError(t, err)
				var payload struct {
					Frontmatter json.RawMessage `json:"frontmatter"`
				}
				require.NoError(t, json.Unmarshal(encoded, &payload))
				require.JSONEq(t, `{"status":"open"}`, string(payload.Frontmatter), tool)
				require.True(t, strings.HasPrefix(result.Content[0].Text, `Frontmatter (JSON): {"status":"open"}`), tool)
			}
		})
	}
}
