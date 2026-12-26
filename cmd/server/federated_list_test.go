package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"trip2g/internal/case/mcp"
	"trip2g/internal/model"
)

type staleRouteEnv struct {
	*app
	checked *model.NoteViews
}

func (e staleRouteEnv) LatestNoteViews() *model.NoteViews {
	return e.checked
}

func (e staleRouteEnv) CanReadNote(context.Context, *model.NoteView) (bool, error) {
	return true, nil
}

func TestFederatedListRejectsReplacedRouteAtClientCreation(t *testing.T) {
	s := newStore(t, "https://consumer.test")
	insertLatestNote(t, s.app, "new.md", "---\nmcp_federation_kb_url: https://other.test/_system/mcp\nmcp_federation_kb_id: peer\n---\nChanged")
	s.load(t)
	require.Len(t, s.app.LatestNoteViews().MCPFederationNotes, 1)
	note := &model.NoteView{Path: "peer.md", MCPFederationKBID: "peer", MCPFederationKBURL: "https://peer.test/_system/mcp"}
	checked := &model.NoteViews{MCPFederationNotes: []*model.MCPFederationNote{model.NewMCPFederationNote(note)}}
	env := staleRouteEnv{app: s.app, checked: checked}
	params := json.RawMessage(`{"name":"federated_list_notes","arguments":{"kb_id":"peer"}}`)
	req := mcp.Request{JSONRPC: "2.0", Method: "tools/call", ID: 1, Params: params}
	resp := mcp.Resolve(t.Context(), env, req)
	require.NotNil(t, resp.Error)
	require.Contains(t, resp.Error.Message, "route changed")
}
