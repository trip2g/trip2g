package mcp_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"trip2g/internal/appreq"
	"trip2g/internal/case/canreadnote"
	"trip2g/internal/case/mcp"
	"trip2g/internal/federation"
	"trip2g/internal/logger"
	"trip2g/internal/mdloader"
	"trip2g/internal/model"
	"trip2g/internal/usertoken"
)

type cataloguePage struct {
	Notes []struct {
		ID        int64  `json:"note_id"`
		Path      string `json:"note_path"`
		Title     string `json:"title"`
		Preview   string `json:"preview"`
		UpdatedAt string `json:"updated_at"`
		VersionID int64  `json:"version_id"`
		URL       string `json:"url"`
		KBID      string `json:"kb_id"`
		OpenURL   string `json:"open_url"`
	} `json:"notes"`
	Next string `json:"next_cursor"`
}

func catalogueSource(id int64, path, text string) mdloader.SourceFile {
	return mdloader.SourceFile{
		PathID: id, VersionID: 100 + id, Path: path, Content: []byte(text),
		CreatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	}
}

func publicSource(id int64, path, text string) mdloader.SourceFile {
	return catalogueSource(id, path, "---\nfree: true\n---\n"+text)
}

func catalogueEnv(t *testing.T, sources ...mdloader.SourceFile) *EnvMock {
	t.Helper()
	opts := mdloader.Options{Sources: sources, Log: &logger.DummyLogger{}}
	views, err := mdloader.Load(opts)
	require.NoError(t, err)
	env := goldenEnv()
	env.LiveNoteViewsFunc = func() *model.NoteViews {
		return views
	}
	env.NoteCanReadFunc = new(catalogueViewer).noteCanRead
	return env
}

type catalogueViewer struct {
	lookups int
}

func (v *catalogueViewer) noteCanRead(ctx context.Context) (func(note *model.NoteView) bool, error) {
	read, _, err := canreadnote.NewReader(ctx, v)
	return read, err
}

func (*catalogueViewer) CurrentFederatedScope(context.Context) ([]string, bool) {
	return nil, false
}

func (*catalogueViewer) CurrentUserToken(ctx context.Context) (*usertoken.Data, error) {
	req, err := appreq.FromCtx(ctx)
	if err != nil {
		return nil, err
	}
	return req.UserToken()
}

func (v *catalogueViewer) ListActiveUserSubgraphs(context.Context, int64) ([]string, error) {
	v.lookups++
	return []string{"docs"}, nil
}

func listPage(t *testing.T, env *EnvMock, tool, args string) (cataloguePage, string) {
	t.Helper()
	resp := callTool(t, env, tool, args)
	require.Nil(t, resp.Error)
	result := resp.Result.(mcp.CallToolResult)
	require.NotEmpty(t, result.Content)
	return decodePayload[cataloguePage](t, result), result.Content[0].Text
}

func TestListNotesUsesVersionTimeAndChecksAccessBeforePaging(t *testing.T) {
	firstBody := "---\nfree: true\ntitle: First\ncreated_at: 1998-01-01\nupdated: 2042-01-01\ndescription: hidden\n---\nFirst **body**."
	newest := catalogueSource(1, "docs/first.md", firstBody)
	newest.CreatedAt = newest.CreatedAt.Add(time.Second)
	env := catalogueEnv(t, newest,
		catalogueSource(2, "docs/a.md", "---\nfree: true\nshare_frontmatter: [description]\ndescription: Shared\n---\nBody"),
		catalogueSource(3, "docs/b.md", "---\nfree: true\n---\nBody"),
		catalogueSource(4, "docs/_system.md", "---\nfree: true\n---\nhidden"),
		catalogueSource(5, "docs/secret.md", "---\nfree: true\nsearch: false\n---\nhidden"),
		catalogueSource(6, "docs/tool.md", "---\nfree: true\nmcp_method: hello\n---\nhidden"),
		catalogueSource(7, "private.md", "hidden"),
		catalogueSource(8, "raw.canvas", `{ "nodes": [], "edges": [] }`),
	)
	first, text := listPage(t, env, "list_notes", `{"limit":2}`)
	require.Len(t, first.Notes, 2)
	note := first.Notes[0]
	require.EqualValues(t, 1, note.ID)
	require.EqualValues(t, 101, note.VersionID)
	require.Equal(t, "2026-01-02T00:00:01Z", note.UpdatedAt)
	require.Equal(t, "docs/first.md", note.Path)
	require.Equal(t, "First", note.Title)
	require.Equal(t, "First body.", note.Preview)
	require.Equal(t, "https://golden.test/docs/first", note.URL)
	require.Empty(t, note.KBID)
	require.EqualValues(t, 3, first.Notes[1].ID)
	require.NotEmpty(t, first.Next)
	require.Contains(t, text, first.Next)
	require.Contains(t, text, note.Path)
	require.Contains(t, text, "version_id: 101")
	require.NotContains(t, text, "hidden")
	second, _ := listPage(t, env, "list_notes", `{"cursor":"`+first.Next+`","limit":1}`)
	require.Len(t, second.Notes, 1)
	require.EqualValues(t, 2, second.Notes[0].ID)
	require.Equal(t, "Shared", second.Notes[0].Preview)
	require.Empty(t, second.Next)
	env.LiveNoteViews().PathMap["docs/a.md"].Free = false
	denied, _ := listPage(t, env, "list_notes", `{"cursor":"`+first.Next+`"}`)
	require.NotNil(t, denied.Notes)
	require.Empty(t, denied.Notes)
	require.Empty(t, denied.Next)
}

func TestListNotesFiltersByLiteralPrefixAndHalfOpenInterval(t *testing.T) {
	later := publicSource(3, "Test[1]/after.md", "After")
	later.CreatedAt = later.CreatedAt.Add(time.Second)
	earlier := publicSource(4, "Test[1]/before.md", "Before")
	earlier.CreatedAt = earlier.CreatedAt.Add(-time.Second)
	env := catalogueEnv(t, later, earlier, publicSource(1, "Test[1]/a.md", "In range"), publicSource(2, "Test1/b.md", "Wrong prefix"))
	page, _ := listPage(t, env, "list_notes", `{"path_prefix":"Test[1]/","updated_since":"2026-01-02T01:00:00+01:00","updated_before":"2026-01-02T00:00:01Z"}`)
	require.Len(t, page.Notes, 1)
	require.EqualValues(t, 1, page.Notes[0].ID)
	require.Empty(t, page.Next)
}

func TestListNotesPreviewOmitsPrivateEmbedsAndTruncatesByRune(t *testing.T) {
	body := strings.Repeat("界", 241)
	env := catalogueEnv(t, catalogueSource(1, "open.md", "![[private]]\n\n"+body), catalogueSource(2, "private.md", "---\ntitle: Hidden title\n---\nSecret"))
	require.Contains(t, string(env.LiveNoteViews().PathMap["open.md"].HTML), "Secret")
	bodyJSON := mcpToolsCallBody(t, "list_notes", map[string]any{})
	ctx := buildMCPFasthttpCtx(bodyJSON, "")
	req := wiredRequest(ctx, env, nil)
	defer appreq.Release(req)
	req.WebhookScoped = true
	req.WebhookReadPatterns = []string{"open.md"}
	_, err := (&mcp.Endpoint{}).Handle(req)
	require.NoError(t, err)
	resp := decodeMCPResponse(t, mcp.Request{Method: "tools/call"}, ctx.Response.Body())
	require.Nil(t, resp.Error)
	page := decodePayload[cataloguePage](t, resp.Result.(mcp.CallToolResult))
	require.Len(t, page.Notes, 1)
	require.Equal(t, strings.Repeat("界", 240), page.Notes[0].Preview)
	require.NotContains(t, string(ctx.Response.Body()), "Hidden title")
	require.NotContains(t, string(ctx.Response.Body()), "Secret")
	require.Len(t, env.NoteCanReadCalls(), 1)
}

func TestListNotesPreviewOmitsFallbackLinksToPrivateNotes(t *testing.T) {
	env := catalogueEnv(t,
		catalogueSource(1, "open.md", "---\nfree: true\n---\n![[private]]\n\nBody."),
		catalogueSource(2, "private.md", "---\ntitle: Hidden title\n---\nSecret"),
	)
	require.Contains(t, string(env.LiveNoteViews().PathMap["open.md"].HTML), ">private</a>")
	page, _ := listPage(t, env, "list_notes", `{}`)
	require.Len(t, page.Notes, 1)
	require.Equal(t, "Body.", page.Notes[0].Preview)
}

func TestListNotesPreviewPreservesOrdinaryLinkText(t *testing.T) {
	env := catalogueEnv(t, publicSource(1, "links.md", "See [the guide](https://example.com/guide) and [the index](/index)."))
	page, _ := listPage(t, env, "list_notes", `{}`)
	require.Len(t, page.Notes, 1)
	require.Equal(t, "See the guide and the index.", page.Notes[0].Preview)
}

func TestFederatedListNotesRejectsConflictingPeerRoutes(t *testing.T) {
	env := goldenEnv()
	views := env.LatestNoteViews()
	other := &model.NoteView{
		PathID: 8, Path: "private.md", MCPFederationKBID: "peer",
		MCPFederationKBURL: "https://unavailable.example/_system/mcp",
	}
	views.MCPFederationNotes = append([]*model.MCPFederationNote{model.NewMCPFederationNote(other)}, views.MCPFederationNotes...)
	env.FederationClientFunc = func(context.Context, string) (model.Federation, error) {
		return nil, errors.New("unexpected peer call")
	}
	resp := callTool(t, env, "federated_list_notes", `{"kb_id":"peer"}`)
	require.Empty(t, env.FederationClientCalls())
	require.NotNil(t, resp.Error)
	require.NotContains(t, resp.Error.Message, "unavailable.example")
	require.NotContains(t, resp.Error.Message, "private.md")
}

func TestFederatedListNotesGuestLinkAcceptsUnicodeButNotExternalPaths(t *testing.T) {
	leaf := catalogueEnv(t,
		catalogueSource(1, "guide.md", "---\nfree: true\n---\nGuide"),
		catalogueSource(2, "external.md", "---\nfree: true\n---\nExternal"),
	)
	leaf.LiveNoteViews().PathMap["guide.md"].Permalink = "/guide/東京"
	leaf.LiveNoteViews().PathMap["external.md"].Permalink = "//outside.example/other"
	hub := catalogueHub(t, leaf, nil)
	page, _ := listPage(t, hub, "federated_list_notes", `{"kb_id":"peer"}`)
	require.Len(t, page.Notes, 2)
	require.Empty(t, page.Notes[0].OpenURL)
	link, err := url.Parse(page.Notes[1].OpenURL)
	require.NoError(t, err)
	require.Equal(t, "/_system/federation/open", link.Path)
	path, err := url.PathUnescape(link.Query().Get("path"))
	require.NoError(t, err)
	require.Equal(t, "/guide/東京", path)
}

func TestListNotesPreviewSkipsTheTitleAndSeparatesBlocks(t *testing.T) {
	env := catalogueEnv(t, publicSource(1, "guide.md", "# Guide\n\n## Details\n\nFirst **line**."))
	note := env.LiveNoteViews().PathMap["guide.md"]
	require.Equal(t, "Guide", note.Title)
	note.HTML = "<h1>Guide</h1><h2>Details</h2><p>First <strong>line</strong>.</p><p>Last.</p>"
	page, _ := listPage(t, env, "list_notes", `{}`)
	require.Len(t, page.Notes, 1)
	require.Equal(t, "Details First line. Last.", page.Notes[0].Preview)
}

func TestFederatedListNotesRejectsMalformedCursorWithoutDialling(t *testing.T) {
	env := goldenEnv()
	env.FederationClientFunc = func(context.Context, string) (model.Federation, error) {
		return nil, errors.New("unexpected peer call")
	}
	for _, cursor := range []string{"!", "e30"} {
		resp := callTool(t, env, "federated_list_notes", `{"kb_id":"peer/base","cursor":"`+cursor+`"}`)
		require.NotNil(t, resp.Error)
		require.Equal(t, mcp.ErrCodeInvalidParams, resp.Error.Code)
	}
	require.Empty(t, env.FederationClientCalls())
}

func TestListNotesLooksUpSubscriptionsOncePerRequest(t *testing.T) {
	env := catalogueEnv(t,
		catalogueSource(1, "open.md", "---\nfree: true\n---\nOpen"),
		catalogueSource(2, "article.md", "---\nsubgraphs: [docs]\n---\nArticle"),
		catalogueSource(3, "restricted.md", "---\nsubgraphs: [other]\n---\nRestricted"),
		catalogueSource(4, "untagged.md", "Untagged"),
	)
	viewer := &catalogueViewer{}
	env.NoteCanReadFunc = viewer.noteCanRead
	guest, _ := listPage(t, env, "list_notes", `{}`)
	require.Len(t, guest.Notes, 1)
	require.Equal(t, "open.md", guest.Notes[0].Path)
	require.Zero(t, viewer.lookups)
	require.Len(t, env.NoteCanReadCalls(), 1)
	body := mcpToolsCallBody(t, "list_notes", map[string]any{})
	ctx := buildMCPFasthttpCtx(body, "Bearer t2g_test")
	resolver := &testPersonalTokenResolver{token: &usertoken.Data{ID: 7, Role: "user"}}
	req := wiredRequest(ctx, env, resolver)
	defer appreq.Release(req)
	_, err := (&mcp.Endpoint{}).Handle(req)
	require.NoError(t, err)
	resp := decodeMCPResponse(t, mcp.Request{Method: "tools/call"}, ctx.Response.Body())
	require.Nil(t, resp.Error)
	page := decodePayload[cataloguePage](t, resp.Result.(mcp.CallToolResult))
	require.Len(t, page.Notes, 3)
	require.Equal(t, "untagged.md", page.Notes[0].Path)
	require.Equal(t, "article.md", page.Notes[1].Path)
	require.Equal(t, "open.md", page.Notes[2].Path)
	require.Equal(t, 1, viewer.lookups)
	require.Len(t, env.NoteCanReadCalls(), 2)
}

func TestListNotesUsesLatestWithAnAPIKey(t *testing.T) {
	env := catalogueEnv(t, catalogueSource(1, "live.md", "Live"))
	env.LatestNoteViewsFunc = catalogueEnv(t, catalogueSource(2, "private.md", "Draft")).LiveNoteViewsFunc
	body := mcpToolsCallBody(t, "list_notes", map[string]any{})
	ctx := buildMCPFasthttpCtx(body, "")
	ctx.Request.Header.Set("X-API-Key", "plain-key")
	req := wiredRequest(ctx, env, nil)
	defer appreq.Release(req)
	_, err := (&mcp.Endpoint{}).Handle(req)
	require.NoError(t, err)
	resp := decodeMCPResponse(t, mcp.Request{Method: "tools/call"}, ctx.Response.Body())
	require.Nil(t, resp.Error)
	page := decodePayload[cataloguePage](t, resp.Result.(mcp.CallToolResult))
	require.Len(t, page.Notes, 1)
	require.Equal(t, "private.md", page.Notes[0].Path)
	require.Empty(t, env.LiveNoteViewsCalls())
	require.Empty(t, env.NoteCanReadCalls())
}

func TestListNotesDefaultsToFiftyAndAcceptsTwoHundred(t *testing.T) {
	sources := make([]mdloader.SourceFile, 200)
	for i := range sources {
		sources[i] = publicSource(int64(i+1), strconv.Itoa(i)+".md", "Body")
	}
	env := catalogueEnv(t, sources...)
	page, _ := listPage(t, env, "list_notes", "")
	require.Len(t, page.Notes, 50)
	require.NotEmpty(t, page.Next)
	all, _ := listPage(t, env, "list_notes", `{"limit":200}`)
	require.Len(t, all.Notes, 200)
	require.Empty(t, all.Next)
}

func TestListNotesRefusesMalformedArgumentsBeforeRouting(t *testing.T) {
	env := goldenEnv()
	for _, args := range []string{
		`{"limit":0}`, `{"limit":-1}`, `{"limit":201}`, `{"limit":1.5}`, `{"path_prefix":true}`,
		`{"updated_since":"2026-01-01"}`, `{"updated_before":"yesterday"}`, `{"updated_before":""}`,
		`{"updated_since":"2026-01-02T00:00:00Z","updated_before":"2026-01-01T00:00:00Z"}`,
		`{"cursor":"not a cursor"}`, `{"cursor":"e30"}`, `{"kb_id":"peer"}`,
		`{"limit":null}`, `{"updated_since":null}`, `{"cursor":null}`, `{"path_prefix":null}`, `{"cursor":""}`,
	} {
		resp := callTool(t, env, "list_notes", args)
		require.NotNil(t, resp.Error, args)
		require.Equal(t, mcp.ErrCodeInvalidParams, resp.Error.Code, args)
	}
	for _, args := range []string{`{}`, `{"kb_ids":["peer"]}`, `{"kb_id":" "}`, `{"kb_id":"peer/"}`, `{"kb_id":"peer//base"}`, `{"kb_id":"peer","limit":201}`} {
		resp := callTool(t, env, "federated_list_notes", args)
		require.NotNil(t, resp.Error, args)
		require.Equal(t, mcp.ErrCodeInvalidParams, resp.Error.Code, args)
	}
	require.Empty(t, env.FederationClientCalls())
}

func TestListNotesUsesSiteCorpusAndFailsClosedOnAccessErrors(t *testing.T) {
	env := catalogueEnv(t, catalogueSource(1, "live.md", "Live"))
	env.LatestNoteViewsFunc = catalogueEnv(t, publicSource(2, "draft.md", "Draft")).LiveNoteViewsFunc
	env.SiteConfigFunc = func(context.Context) model.SiteConfig {
		return model.SiteConfig{ShowDraftVersions: true}
	}
	page, _ := listPage(t, env, "list_notes", `{}`)
	require.Len(t, page.Notes, 1)
	require.Equal(t, "draft.md", page.Notes[0].Path)
	env.NoteCanReadFunc = func(context.Context) (func(note *model.NoteView) bool, error) {
		return nil, errors.New("private/path.md")
	}
	resp := callTool(t, env, "list_notes", `{}`)
	require.NotNil(t, resp.Error)
	require.Equal(t, mcp.ErrCodeInternal, resp.Error.Code)
	require.NotContains(t, resp.Error.Message, "private/path.md")
}

func TestFederatedListNotesRespectsDepthAndRouteAccess(t *testing.T) {
	env := goldenEnv()
	resp := callTool(t, env, "federated_list_notes", `{"kb_id":"peer/a/b/c"}`)
	require.NotNil(t, resp.Error)
	require.Contains(t, resp.Error.Message, "depth")
	env.CanReadNoteFunc = func(context.Context, *model.NoteView) (bool, error) {
		return false, nil
	}
	resp = callTool(t, env, "federated_list_notes", `{"kb_id":"peer"}`)
	require.Nil(t, resp.Error)
	status := decodePayload[mcp.FederationStatusPayload](t, resp.Result.(mcp.CallToolResult))
	require.Equal(t, "federation_not_configured", status.Status)
	require.Empty(t, status.ConnectedKBIDs)
	require.Empty(t, env.FederationClientCalls())
}

func catalogueHub(t *testing.T, peer *EnvMock, grants []string) *EnvMock {
	t.Helper()
	secret := []byte("catalogue-test-key")
	withInboundKey(peer, secret, "test", grants)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		ctx := buildMCPFasthttpCtx(body, r.Header.Get("Authorization"))
		ctx.Request.Header.Set("X-MCP-Federation-Depth", r.Header.Get("X-Mcp-Federation-Depth"))
		req := wiredRequest(ctx, peer, nil)
		defer appreq.Release(req)
		_, err = (&mcp.Endpoint{}).Handle(req)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = w.Write(ctx.Response.Body())
	}))
	t.Cleanup(server.Close)
	hub := goldenEnv()
	const timeout = 10 * time.Second
	hub.FederatedFanoutTimeoutFunc = func() time.Duration {
		return timeout
	}
	hub.FederationClientFunc = func(ctx context.Context, id string) (model.Federation, error) {
		params := model.FederationPeer{KBID: id, KBURL: server.URL, KID: "test", Secret: secret, Depth: mcp.FederationDepthFromContext(ctx)}
		return federation.NewClient(params, nil, true, timeout), nil
	}
	return hub
}

func TestFederatedListNotesUsesSourceGrantAndOnlyDirectGuestLinks(t *testing.T) {
	leaf := catalogueEnv(t,
		catalogueSource(1, "read/a.md", "---\nfree: true\n---\nPublic"),
		catalogueSource(2, "read/b.md", "---\nsubgraphs: [docs]\n---\nGranted"),
		catalogueSource(3, "read/c.md", "---\nsubgraphs: [other]\n---\nSecret"),
		catalogueSource(4, "other.md", "Unrelated"),
	)
	hub := catalogueHub(t, leaf, nil)
	page, text := listPage(t, hub, "federated_list_notes", `{"kb_id":"peer"}`)
	require.Len(t, page.Notes, 1)
	require.EqualValues(t, 1, page.Notes[0].ID)
	require.Equal(t, "peer", page.Notes[0].KBID)
	require.Contains(t, page.Notes[0].OpenURL, "/_system/federation/open?")
	require.Contains(t, text, page.Notes[0].OpenURL)
	require.NotContains(t, text, "Secret")
	middle := catalogueHub(t, leaf, []string{"docs"})
	middle.LatestNoteViews().MCPFederationNotes[0].ID = "base"
	root := catalogueHub(t, middle, []string{"docs"})
	args := `{"kb_id":"peer/base","path_prefix":"read/","limit":1,"updated_since":"2026-01-02T00:00:00Z","updated_before":"2026-01-03T00:00:00Z"`
	first, nestedText := listPage(t, root, "federated_list_notes", args+`}`)
	require.Len(t, first.Notes, 1)
	require.EqualValues(t, 2, first.Notes[0].ID)
	require.Equal(t, "peer/base", first.Notes[0].KBID)
	require.Equal(t, "Granted", first.Notes[0].Preview)
	require.Empty(t, first.Notes[0].OpenURL)
	require.Contains(t, nestedText, "peer/base")
	require.NotContains(t, nestedText, "/_system/federation/open")
	require.NotEmpty(t, first.Next)
	last, _ := listPage(t, root, "federated_list_notes", args+`,"cursor":"`+first.Next+`"}`)
	require.Len(t, last.Notes, 1)
	require.EqualValues(t, 1, last.Notes[0].ID)
	require.Empty(t, last.Next)
	leaf.LatestNoteViewsFunc = leaf.LiveNoteViewsFunc
	note := first.Notes[0]
	read := callTool(t, root, "federated_note_html", `{"kb_id":"`+note.KBID+`","path":"`+note.Path+`"}`)
	require.Nil(t, read.Error)
	require.Contains(t, read.Result.(mcp.CallToolResult).Content[0].Text, "Granted")
	require.Empty(t, leaf.NoteCanReadCalls())
}
