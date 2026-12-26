package mcp_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"trip2g/internal/appreq"
	"trip2g/internal/case/mcp"
	"trip2g/internal/mdloader"
	"trip2g/internal/model"
)

const catalogueWireLimit = 1 << 20

func largeCatalogue(t *testing.T, count, pathBytes int) *EnvMock {
	t.Helper()
	sources := make([]mdloader.SourceFile, count)
	for i := range sources {
		sources[i] = catalogueSource(int64(i+1), strconv.Itoa(i+1)+".md", "---\nfree: true\n---\n"+strings.Repeat("界", 240))
	}
	env := catalogueEnv(t, sources...)
	for _, note := range env.LiveNoteViews().List {
		note.Permalink = "/" + strings.Repeat("x", pathBytes) + "/" + note.Path
	}
	return env
}

func catalogueWirePage(t *testing.T, env *EnvMock, args map[string]string, id string) (cataloguePage, int) {
	t.Helper()
	if args == nil {
		args = map[string]string{}
	}
	name := "list_notes"
	if args["kb_id"] != "" {
		name = "federated_list_notes"
	}
	raw, err := json.Marshal(args)
	require.NoError(t, err)
	params, err := json.Marshal(mcp.CallToolParams{Name: name, Arguments: raw})
	require.NoError(t, err)
	req := mcp.Request{JSONRPC: "2.0", Method: "tools/call", Params: params, ID: id}
	wire, err := rawMCPCall(env, req)
	require.NoError(t, err)
	require.LessOrEqual(t, len(wire), catalogueWireLimit)
	resp := decodeMCPResponse(t, req, wire)
	require.Nil(t, resp.Error)
	result := resp.Result.(mcp.CallToolResult)
	page := decodePayload[cataloguePage](t, result)
	if page.Next != "" {
		require.Contains(t, result.Content[0].Text, "next_cursor: "+page.Next)
	}
	return page, len(wire)
}

func TestListNotesFitsActualEnvelopeAndKeepsTheLastCardWhole(t *testing.T) {
	env := largeCatalogue(t, 1, 8)
	note := env.LiveNoteViews().List[0]
	id := "-9223372036854775808"
	_, initial := catalogueWirePage(t, env, nil, id)
	note.Title += strings.Repeat("x", (catalogueWireLimit-initial)/2)
	last, size := catalogueWirePage(t, env, nil, id)
	require.GreaterOrEqual(t, size, catalogueWireLimit-1)
	require.Len(t, last.Notes, 1)
	require.Equal(t, note.Title, last.Notes[0].Title)
	require.Empty(t, last.Next)
	hub := catalogueHub(t, env, nil)
	client, err := hub.FederationClient(t.Context(), "peer")
	require.NoError(t, err)
	result, err := client.ListNotes(t.Context(), model.MCPListNotesParams{})
	require.NoError(t, err)
	var received cataloguePage
	err = json.Unmarshal(result.StructuredContent, &received)
	require.NoError(t, err)
	require.Equal(t, last, received)
	note.Title += "x"
	params := json.RawMessage(`{"name":"list_notes","arguments":{}}`)
	req := mcp.Request{JSONRPC: "2.0", Method: "tools/call", Params: params, ID: id}
	resp := callMCP(t, env, req)
	require.NotNil(t, resp.Error)
	require.Contains(t, resp.Error.Message, "1 MiB")
}

func TestListNotesModernClientUsesTheSamePageAsFederation(t *testing.T) {
	env := largeCatalogue(t, 2, 8)
	note := env.LiveNoteViews().PathMap["2.md"]
	params := json.RawMessage(`{"name":"list_notes","arguments":{},` + discoverMeta[1:])
	req := mcp.Request{JSONRPC: "2.0", Method: "tools/call", Params: params, ID: "modern"}
	call := func() []byte {
		ctx := buildMCPFasthttpCtx(marshalMCPRequest(req), "")
		ctx.Request.Header.Set("MCP-Protocol-Version", "2026-07-28")
		ctx.Request.Header.Set("Mcp-Name", "list_notes")
		request := wiredRequest(ctx, env, nil)
		defer appreq.Release(request)
		_, err := (&mcp.Endpoint{}).Handle(request)
		require.NoError(t, err)
		return ctx.Response.Body()
	}
	for _, entry := range env.LiveNoteViews().List {
		entry.Title = strings.Repeat("x", catalogueWireLimit/4)
	}
	want, _ := catalogueWirePage(t, env, nil, "-9223372036854775808")
	require.Len(t, want.Notes, 1)
	require.NotEmpty(t, want.Next)
	wire := call()
	require.Contains(t, string(wire), `"resultType":"complete"`)
	require.LessOrEqual(t, len(wire), catalogueWireLimit)
	resp := decodeMCPResponse(t, req, wire)
	require.Nil(t, resp.Error)
	got := decodePayload[cataloguePage](t, resp.Result.(mcp.CallToolResult))
	require.Equal(t, want, got)
	note.Title = strings.Repeat("x", catalogueWireLimit/2)
	resp = decodeMCPResponse(t, req, call())
	require.NotNil(t, resp.Error)
	require.Contains(t, resp.Error.Message, "1 MiB")
}

func TestFederatedListNotesResumesWhenPeerHadNoCursor(t *testing.T) {
	leaf := largeCatalogue(t, 200, 820)
	hub := catalogueHub(t, leaf, nil)
	local, _ := listPage(t, leaf, "list_notes", `{"limit":200}`)
	require.Len(t, local.Notes, 200)
	require.Empty(t, local.Next)
	first, _ := listPage(t, hub, "federated_list_notes", `{"kb_id":"peer","limit":200}`)
	require.NotEmpty(t, first.Next)
	require.Less(t, len(first.Notes), 200)
	args := `{"kb_id":"peer","limit":200,"cursor":"` + first.Next + `"}`
	last, _ := listPage(t, hub, "federated_list_notes", args)
	require.Empty(t, last.Next)
	all := slices.Concat(first.Notes, last.Notes)
	require.Len(t, all, 200)
	for i, item := range all {
		require.Equal(t, local.Notes[i].ID, item.ID)
		require.NotEmpty(t, item.OpenURL)
	}
}

func TestListNotesDoesNotSkipAnOversizedCardAfterASmallOne(t *testing.T) {
	env := largeCatalogue(t, 3, 10)
	env.LiveNoteViews().PathMap["2.md"].Title = strings.Repeat("&", 100000)
	first, _ := listPage(t, env, "list_notes", `{}`)
	require.Len(t, first.Notes, 1)
	require.EqualValues(t, 3, first.Notes[0].ID)
	require.NotEmpty(t, first.Next)
	resp := callTool(t, env, "list_notes", `{"cursor":"`+first.Next+`"}`)
	require.NotNil(t, resp.Error)
	require.Contains(t, resp.Error.Message, "1 MiB")
}

func TestFederatedListNotesRepaginatesAtEachHop(t *testing.T) {
	leaf := largeCatalogue(t, 7, 70000)
	middle := catalogueHub(t, leaf, nil)
	middle.LatestNoteViews().MCPFederationNotes[0].ID = "base"
	root := catalogueHub(t, middle, []string{"docs"})
	local, _ := catalogueWirePage(t, leaf, nil, "local")
	require.Len(t, local.Notes, 4)
	require.NotEmpty(t, local.Next)
	direct, _ := catalogueWirePage(t, middle, map[string]string{"kb_id": "base"}, "direct")
	require.Len(t, direct.Notes, 2)
	require.NotEmpty(t, direct.Next)
	require.NotEqual(t, local.Next, direct.Next)
	require.NotEmpty(t, direct.Notes[0].OpenURL)
	args := map[string]string{"kb_id": "peer/base"}
	want := int64(7)
	for range 7 {
		page, _ := catalogueWirePage(t, root, args, "client")
		require.Len(t, page.Notes, min(2, int(want)))
		for _, item := range page.Notes {
			require.Equal(t, want, item.ID)
			require.Equal(t, "peer/base", item.KBID)
			require.Empty(t, item.OpenURL)
			require.Equal(t, strings.Repeat("界", 240), item.Preview)
			require.Equal(t, "https://golden.test/"+strings.Repeat("x", 70000)+"/"+item.Path, item.URL)
			want--
		}
		if page.Next == "" {
			require.Zero(t, want)
			return
		}
		require.NotEqual(t, args["cursor"], page.Next)
		args["cursor"] = page.Next
	}
	t.Fatal("catalogue did not finish")
}

func TestFederatedListNotesFailsWhenOneCardCannotFit(t *testing.T) {
	for _, pathBytes := range []int{230000, 360000} {
		leaf := largeCatalogue(t, 1, pathBytes)
		middle := catalogueHub(t, leaf, nil)
		root := catalogueHub(t, middle, []string{"docs"})
		resp := callTool(t, root, "federated_list_notes", `{"kb_id":"peer/peer"}`)
		require.NotNil(t, resp.Error)
		require.Contains(t, resp.Error.Message, "1 MiB")
		require.Nil(t, resp.Result)
	}
}

func TestListNotesTransportBoundary(t *testing.T) {
	for _, modern := range []bool{false, true} {
		t.Run("modern="+strconv.FormatBool(modern), func(t *testing.T) {
			env := largeCatalogue(t, 1, 8)
			note := env.LiveNoteViews().List[0]
			params := json.RawMessage(`{"name":"list_notes","arguments":{}}`)
			if modern {
				params = json.RawMessage(`{"name":"list_notes","arguments":{},` + discoverMeta[1:])
			}
			req := mcp.Request{JSONRPC: "2.0", Method: "tools/call", Params: params, ID: strings.Repeat("x", 64)}
			call := func() (mcp.Response, int) {
				ctx := buildMCPFasthttpCtx(marshalMCPRequest(req), "")
				if modern {
					ctx.Request.Header.Set("MCP-Protocol-Version", "2026-07-28")
					ctx.Request.Header.Set("Mcp-Name", "list_notes")
				}
				request := wiredRequest(ctx, env, nil)
				defer appreq.Release(request)
				_, err := (&mcp.Endpoint{}).Handle(request)
				require.NoError(t, err)
				wire := ctx.Response.Body()
				require.LessOrEqual(t, len(wire), catalogueWireLimit)
				return decodeMCPResponse(t, req, wire), len(wire)
			}
			resp, initial := call()
			require.Nil(t, resp.Error)
			note.Title += strings.Repeat("x", (catalogueWireLimit-initial)/2)
			resp, size := call()
			require.Nil(t, resp.Error)
			require.GreaterOrEqual(t, size, catalogueWireLimit-1)
			note.Title += "x"
			resp, _ = call()
			require.NotNil(t, resp.Error)
			require.Contains(t, resp.Error.Message, "1 MiB")

			env = largeCatalogue(t, 2, 8)
			resp, initial = call()
			require.Nil(t, resp.Error)
			env.LiveNoteViews().PathMap["1.md"].Title += strings.Repeat("x", (catalogueWireLimit-initial)/2+1)
			resp, _ = call()
			require.Nil(t, resp.Error)
			page := decodePayload[cataloguePage](t, resp.Result.(mcp.CallToolResult))
			require.Len(t, page.Notes, 1)
			require.EqualValues(t, 2, page.Notes[0].ID)
			require.NotEmpty(t, page.Next)
			last, _ := listPage(t, env, "list_notes", `{"cursor":"`+page.Next+`"}`)
			require.Len(t, last.Notes, 1)
			require.EqualValues(t, 1, last.Notes[0].ID)
			require.Empty(t, last.Next)
		})
	}
}
