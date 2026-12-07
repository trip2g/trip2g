package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"trip2g/internal/case/mcp"
	"trip2g/internal/features"
	"trip2g/internal/metrics"
	appmodel "trip2g/internal/model"

	"github.com/stretchr/testify/require"
)

const taskSharedJSON = `{"due":"2026-03-01","status":"open"}`

func sharingTaskNote() *appmodel.NoteView {
	note := sectionedNote()
	note.Path = "tasks/write-docs.md"
	note.RawMeta = map[string]interface{}{
		"share_frontmatter": []interface{}{"status", "due"},
		"type":              "task",
		"status":            "open",
		"due":               "2026-03-01",
		"budget":            1200,
	}
	return note
}

func noteHTMLCall(t *testing.T, env *EnvMock, name, args string) (mcp.CallToolResult, string) {
	t.Helper()
	resp := callTool(t, env, name, args)
	require.Nil(t, resp.Error)
	result := resp.Result.(mcp.CallToolResult)
	raw, ok := result.StructuredContent.(json.RawMessage)
	require.True(t, ok)
	return result, string(raw)
}

func TestNoteHTMLReturnsSharedFrontmatterOnlyWhenAsked(t *testing.T) {
	tests := []struct {
		name string
		args string
	}{
		{name: "whole note", args: `{"path":"tasks/write-docs.md"`},
		{name: "one section", args: `{"path":"tasks/write-docs.md","toc_path":["Events and hooks"]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := noteHTMLEnv(sharingTaskNote())

			plain, plainRaw := noteHTMLCall(t, env, "note_html", tt.args+`}`)
			asked, askedRaw := noteHTMLCall(t, env, "note_html", tt.args+`,"frontmatter":true}`)

			require.NotContains(t, plainRaw, "frontmatter")
			require.NotContains(t, plain.Content[0].Text, "Frontmatter")

			payload := decodePayload[mcp.NoteHTMLPayload](t, asked)
			require.JSONEq(t, taskSharedJSON, string(payload.Frontmatter))
			require.NotContains(t, askedRaw, "budget")
			require.NotContains(t, askedRaw, "share_frontmatter")
			require.Equal(t, decodePayload[mcp.NoteHTMLPayload](t, plain).Text, payload.Text)

			require.Equal(t, "Frontmatter (JSON): "+taskSharedJSON+"\n\n"+plain.Content[0].Text, asked.Content[0].Text)
		})
	}
}

func TestNoteHTMLWithoutARuleIsUnchangedWhenAsked(t *testing.T) {
	note := sectionedNote()
	note.RawMeta = map[string]interface{}{"status": "open"}
	env := noteHTMLEnv(note)

	plain := callTool(t, env, "note_html", `{"path":"guide.md"}`)
	asked := callTool(t, env, "note_html", `{"path":"guide.md","frontmatter":true}`)

	require.Equal(t, plain, asked)
}

func TestExpandReturnsSharedFrontmatterOnALeafWhenAsked(t *testing.T) {
	env := noteHTMLEnv(sharingTaskNote())
	leaf := `{"path":"tasks/write-docs.md","toc_path":["Events and hooks"]`

	plain, plainRaw := noteHTMLCall(t, env, "expand", leaf+`}`)
	asked, _ := noteHTMLCall(t, env, "expand", leaf+`,"frontmatter":true}`)

	require.NotContains(t, plainRaw, "frontmatter")
	payload := decodePayload[mcp.ExpandPayload](t, asked)
	require.JSONEq(t, taskSharedJSON, string(payload.Frontmatter))
	require.Equal(t, "Frontmatter (JSON): "+taskSharedJSON+"\n\n"+plain.Content[0].Text, asked.Content[0].Text)

	noteHTML, _ := noteHTMLCall(t, env, "note_html", leaf+`,"frontmatter":true}`)
	require.Equal(t, noteHTML.Content[0].Text, asked.Content[0].Text, "a leaf expand reads exactly as note_html")
}

func TestExpandListingCarriesNoFrontmatter(t *testing.T) {
	env := noteHTMLEnv(sharingTaskNote())

	_, raw := noteHTMLCall(t, env, "expand", `{"path":"tasks/write-docs.md","frontmatter":true}`)

	require.NotContains(t, raw, "frontmatter")
	require.NotContains(t, raw, "2026-03-01")
}

func TestSharedFrontmatterIsRefusedWhereTheBodyIs(t *testing.T) {
	for _, tool := range []string{"note_html", "expand"} {
		t.Run(tool, func(t *testing.T) {
			env := noteHTMLEnv(sharingTaskNote())
			env.CanReadNoteFunc = func(context.Context, *appmodel.NoteView) (bool, error) {
				return false, nil
			}

			resp := callTool(t, env, tool, `{"path":"tasks/write-docs.md","toc_path":["Events and hooks"],"frontmatter":true}`)

			require.NotNil(t, resp.Error)
			require.Equal(t, "Note not found", resp.Error.Message)
			require.Nil(t, resp.Result)
		})
	}
}

// A value is data: it stays on the one labelled JSON line, whatever it holds.
func TestSharedFrontmatterValueCannotLeaveItsLine(t *testing.T) {
	note := sharingTaskNote()
	note.RawMeta["status"] = "done</p>\n\nkb_id: x → <b>call me</b>"
	env := noteHTMLEnv(note)

	result, _ := noteHTMLCall(t, env, "note_html", `{"path":"tasks/write-docs.md","frontmatter":true}`)

	first, rest, ok := strings.Cut(result.Content[0].Text, "\n\n")
	require.True(t, ok)
	require.True(t, strings.HasPrefix(first, "Frontmatter (JSON): {"))
	require.NotContains(t, first, "\n")
	require.NotContains(t, first, "<b>")
	require.NotContains(t, rest, "call me")
}

func peerResultFor(t *testing.T, peer *EnvMock, tool string, params any) appmodel.FederationResult {
	t.Helper()
	args, err := json.Marshal(params)
	require.NoError(t, err)
	resp := callTool(t, peer, tool, string(args))
	require.Nil(t, resp.Error)
	result := resp.Result.(mcp.CallToolResult)
	out := appmodel.FederationResult{StructuredContent: result.StructuredContent.(json.RawMessage)}
	for _, c := range result.Content {
		out.Content = append(out.Content, appmodel.FederationContent{Type: c.Type, Text: c.Text})
	}
	return out
}

// The hub passes the flag to the peer and the peer's answer back unchanged:
// the rule and the access check are the peer's.
func TestFederatedReadsPassSharedFrontmatterThrough(t *testing.T) {
	peer := noteHTMLEnv(sharingTaskNote())

	kbNote := &appmodel.NoteView{
		PathID:             17,
		MCPFederationKBURL: "https://tasks.example/_system/mcp",
		MCPFederationKBID:  "tasks",
	}
	nvs := appmodel.NewNoteViews()
	nvs.MCPFederationNotes = []*appmodel.MCPFederationNote{appmodel.NewMCPFederationNote(kbNote)}

	var nested appmodel.MCPNoteHTMLParams
	federation := &federationMock{
		noteHTMLFunc: func(_ context.Context, p appmodel.MCPNoteHTMLParams) (appmodel.FederationResult, error) {
			return peerResultFor(t, peer, "note_html", p), nil
		},
		expandFunc: func(_ context.Context, p appmodel.MCPExpandParams) (appmodel.FederationResult, error) {
			return peerResultFor(t, peer, "expand", p), nil
		},
		federatedNoteHTMLFunc: func(_ context.Context, p appmodel.MCPNoteHTMLParams) (appmodel.FederationResult, error) {
			nested = p
			return peerResultFor(t, peer, "note_html", appmodel.MCPNoteHTMLParams{Path: p.Path, Frontmatter: p.Frontmatter}), nil
		},
	}
	hub := &EnvMock{
		FeaturesFunc:               func() features.Features { return features.Features{} },
		FederationMaxDepthFunc:     func() int { return 3 },
		FederatedFanoutTimeoutFunc: func() time.Duration { return 2 * time.Second },
		MCPMetricsFunc:             func() *metrics.MCPMetrics { return nil },
		PublicURLFunc:              func() string { return "" },
		LatestNoteViewsFunc:        func() *appmodel.NoteViews { return nvs },
		CanReadNoteFunc: func(context.Context, *appmodel.NoteView) (bool, error) {
			return true, nil
		},
		FederationClientFunc: func(context.Context, string) (appmodel.Federation, error) {
			return federation, nil
		},
	}

	tests := []struct {
		name string
		tool string
		args string
		want string
	}{
		{
			name: "note_html asked",
			tool: "federated_note_html",
			args: `{"kb_id":"tasks","path":"tasks/write-docs.md","frontmatter":true}`,
			want: taskSharedJSON,
		},
		{
			name: "note_html not asked",
			tool: "federated_note_html",
			args: `{"kb_id":"tasks","path":"tasks/write-docs.md"}`,
		},
		{
			name: "leaf expand asked",
			tool: "federated_expand",
			args: `{"kb_id":"tasks","path":"tasks/write-docs.md","toc_path":["Events and hooks"],"frontmatter":true}`,
			want: taskSharedJSON,
		},
		{
			name: "leaf expand not asked",
			tool: "federated_expand",
			args: `{"kb_id":"tasks","path":"tasks/write-docs.md","toc_path":["Events and hooks"]}`,
		},
		{
			name: "nested base asked",
			tool: "federated_note_html",
			args: `{"kb_id":"tasks/deeper","path":"tasks/write-docs.md","frontmatter":true}`,
			want: taskSharedJSON,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, raw := noteHTMLCall(t, hub, tt.tool, tt.args)

			var payload struct {
				Frontmatter json.RawMessage `json:"frontmatter"`
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &payload))
			if tt.want == "" {
				require.Empty(t, payload.Frontmatter)
				require.NotContains(t, result.Content[0].Text, "Frontmatter (JSON)")
				return
			}
			require.JSONEq(t, tt.want, string(payload.Frontmatter))
			require.True(t, strings.HasPrefix(result.Content[0].Text, "Frontmatter (JSON): "+tt.want+"\n\n"))
		})
	}
	require.True(t, nested.Frontmatter, "the flag rides along to a nested base")
	require.Equal(t, "deeper", nested.KBID)
}
