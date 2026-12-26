package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"

	"trip2g/internal/appreq"
	"trip2g/internal/configregistry"
	"trip2g/internal/db"
	"trip2g/internal/graph/model"
	"trip2g/internal/noteloader"
)

const (
	syncKey    = "test-sync-key"
	firstPage  = "---\nfree: true\n---\nFirst page\n\n![[image.png]]\n"
	secondPage = "---\nfree: true\n---\nSecond page\n\n![[image.png]]\n"
)

func newSyncStore(t *testing.T) *store {
	t.Helper()
	s := newStore(t, "https://consumer.test")
	a := s.app
	a.conn.SetMaxOpenConns(2)
	a.config.MaxRequestBodySize = 1
	key := db.InsertAPIKeyParams{Value: sha256Hex(syncKey), CreatedBy: s.adminID, Description: "sync"}
	_, err := a.WriteQueries.InsertAPIKey(t.Context(), key)
	require.NoError(t, err)
	params := db.InsertConfigChangeParams{ValueID: configregistry.ConfigShowDraftVersions, CreatedBy: s.adminID}
	change, err := a.WriteQueries.InsertConfigChange(t.Context(), params)
	require.NoError(t, err)
	err = a.WriteQueries.InsertConfigBoolValue(t.Context(), db.InsertConfigBoolValueParams{ChangeID: change.ID, Value: false})
	require.NoError(t, err)
	s.load(t)
	a.liveNoteLoader = noteloader.New("live", makeLiveNoteLoaderWrapper(a), a.config.MDLoaderConfig)
	require.False(t, a.SiteConfig(t.Context()).ShowDraftVersions)
	return s
}

type syncVersion struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
}

type syncResult struct {
	TypeName       string                   `json:"__typename"`
	Notes          []syncVersion            `json:"notes"`
	Updated        []syncVersion            `json:"updated"`
	HashMismatches []model.NoteHashMismatch `json:"hashMismatches"`
	Success        bool                     `json:"success"`
	UploadSkipped  bool                     `json:"uploadSkipped"`
}

func (s *store) syncMutation(t *testing.T, query string, input any, file string) syncResult {
	t.Helper()
	ctx := &fasthttp.RequestCtx{}
	ctx.Init(&fasthttp.Request{}, nil, nil)
	r := &ctx.Request
	r.SetRequestURI("/_system/graphql")
	r.Header.SetHost("consumer.test")
	r.Header.SetMethod(http.MethodPost)
	r.Header.Set("X-API-Key", syncKey)
	payload := map[string]any{"query": query, "variables": map[string]any{"input": input}}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	contentType := "application/json"
	if file != "" {
		body, contentType = imageMultipart(t, body, file)
	}
	r.Header.SetContentType(contentType)
	r.SetBody(body)
	s.handler(ctx)
	response := ctx.Response.Body()
	require.Equal(t, http.StatusOK, ctx.Response.StatusCode(), string(response))
	var reply struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Result syncResult `json:"result"`
		} `json:"data"`
	}
	err = json.Unmarshal(response, &reply)
	require.NoError(t, err, string(response))
	require.Empty(t, reply.Errors, string(response))
	require.NotEmpty(t, reply.Data.Result.TypeName, string(response))
	require.NotEqual(t, "ErrorPayload", reply.Data.Result.TypeName, string(response))
	return reply.Data.Result
}

const syncPushMutation = `mutation($input: PushNotesInput!) {
	result: pushNotes(input: $input) {
		__typename ... on ErrorPayload { message }
		... on PushNotesPayload { notes { path } updated { id path } hashMismatches { path actualHash } }
	}
}`

func (s *store) pushPage(t *testing.T, content string, skipCommit bool) int64 {
	t.Helper()
	input := model.PushNotesInput{
		SkipCommit: &skipCommit,
		Updates:    []model.PushNoteInput{{Path: "page.md", Content: content}},
	}
	result := s.syncMutation(t, syncPushMutation, input, "")
	require.Empty(t, result.HashMismatches)
	require.Len(t, result.Updated, 1)
	require.Equal(t, "page.md", result.Updated[0].Path)
	require.Positive(t, result.Updated[0].ID)
	return result.Updated[0].ID
}

func imageMultipart(t *testing.T, operations []byte, content string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	require.NoError(t, w.WriteField("operations", string(operations)))
	require.NoError(t, w.WriteField("map", `{"0":["variables.input.file"]}`))
	part, err := w.CreateFormFile("0", "image.png")
	require.NoError(t, err)
	_, err = io.WriteString(part, content)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return buf.Bytes(), w.FormDataContentType()
}

func (s *store) uploadImage(t *testing.T, versionID int64, content string, skipCommit bool) bool {
	t.Helper()
	const query = `mutation($input: UploadNoteAssetInput!) {
		result: uploadNoteAsset(input: $input) {
			__typename ... on ErrorPayload { message }
			... on UploadNoteAssetPayload { uploadSkipped }
		}
	}`
	input := map[string]any{
		"noteId": versionID, "skipCommit": skipCommit, "path": "image.png", "absolutePath": "image.png",
		"file": nil, "sha256Hash": sha256Hex(content),
	}
	return s.syncMutation(t, query, input, content).UploadSkipped
}

func (s *store) commitSync(t *testing.T) []syncVersion {
	t.Helper()
	const query = `mutation {
		result: commitNotes {
			__typename ... on ErrorPayload { message }
			... on CommitNotesPayload { success updated { id path } }
		}
	}`
	result := s.syncMutation(t, query, nil, "")
	require.True(t, result.Success)
	return result.Updated
}

func (s *store) changeRelease(t *testing.T, operation, payload string) int64 {
	t.Helper()
	ctx := newTestRequest(t, s.app)
	session, err := appreq.FromCtx(ctx)
	require.NoError(t, err)
	session.TokenManager = s.app.tokenManager
	token, err := s.app.SetupUserToken(ctx, s.adminID)
	require.NoError(t, err)
	query := `mutation { admin { result: ` + operation + ` {
		__typename ... on ErrorPayload { message } ... on ` + payload + ` { release { id } }
	} } }`
	body, err := json.Marshal(map[string]string{"query": query})
	require.NoError(t, err)
	response := adminGraphQL(t, s, func(req *fasthttp.Request) {
		req.Header.SetCookie(s.app.config.UserToken.CookieName, token)
		req.SetBody(body)
	})
	var reply struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Admin struct {
				Result model.CreateReleasePayload `json:"result"`
			} `json:"admin"`
		} `json:"data"`
	}
	err = json.Unmarshal([]byte(response), &reply)
	require.NoError(t, err, response)
	require.Empty(t, reply.Errors, response)
	require.NotNil(t, reply.Data.Admin.Result.Release, response)
	return reply.Data.Admin.Result.Release.ID
}

func (s *store) publishPage(t *testing.T, title string) int64 {
	t.Helper()
	return s.changeRelease(t, `createRelease(input: {title: `+strconv.Quote(title)+`})`, "CreateReleasePayload")
}

func (s *store) requireLiveImage(t *testing.T, versionID int64, content string) {
	t.Helper()
	live := s.app.LiveNoteViews()
	require.Len(t, live.List, 1)
	note := live.List[0]
	require.Equal(t, versionID, note.VersionID)
	asset := note.AssetReplaces["image.png"]
	require.NotNil(t, asset)
	assert.Equal(t, sha256Hex(content), asset.Hash)
	assert.Contains(t, string(note.HTML), asset.URL)
	status, body, _ := s.get(t, asset.URL)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, content, body)
}

func TestDelayedImageAndRetryKeepTheMarkdownHash(t *testing.T) {
	s := newSyncStore(t)
	id := s.pushPage(t, firstPage, false)
	require.NotNil(t, s.app.LatestNoteViews().GetByVersionID(id))
	require.False(t, s.uploadImage(t, id, "original", false))
	views := s.app.LatestNoteViews()
	require.Len(t, views.List, 1)
	latest := views.List[0]
	require.NotNil(t, latest.AssetReplaces["image.png"])
	require.Equal(t, sha256Hex("original"), latest.AssetReplaces["image.png"].Hash)
	require.True(t, s.uploadImage(t, latest.VersionID, "original", false))
	require.Equal(t, latest.VersionID, s.pushPage(t, firstPage, false))
	hash, err := s.app.LatestNoteContentHash(t.Context(), "page.md")
	require.NoError(t, err)
	require.Equal(t, contentHash(firstPage), hash)
	s.publishPage(t, "first")
	s.requireLiveImage(t, latest.VersionID, "original")
}

func (s *store) restoreRelease(t *testing.T, id int64) {
	t.Helper()
	operation := `makeReleaseLive(input: {id: ` + strconv.FormatInt(id, 10) + `})`
	require.Equal(t, id, s.changeRelease(t, operation, "MakeReleaseLivePayload"))
}

func TestReleaseSwitchPreservesLegacyInheritedImage(t *testing.T) {
	s := newSyncStore(t)
	first := insertLatestNote(t, s.app, "page.md", firstPage)
	s.attach(t, first, "image.png", "original")
	_, err := s.app.PrepareLatestNotes(t.Context(), false)
	require.NoError(t, err)
	release := s.publishPage(t, "first")

	second := insertLatestNote(t, s.app, "page.md", secondPage)
	_, err = s.app.PrepareLatestNotes(t.Context(), false)
	require.NoError(t, err)
	s.publishPage(t, "second")
	s.requireLiveImage(t, second, "original")
	s.restoreRelease(t, release)
	s.requireLiveImage(t, first, "original")
	require.NotNil(t, s.app.LatestNoteViews().GetByVersionID(second))
}

func (s *store) publishOriginalImage(t *testing.T) (int64, int64) {
	t.Helper()
	id := s.pushPage(t, firstPage, true)
	require.False(t, s.uploadImage(t, id, "original", true))
	updated := s.commitSync(t)
	require.Len(t, updated, 1)
	release := s.publishPage(t, "first")
	s.requireLiveImage(t, updated[0].ID, "original")
	return updated[0].ID, release
}

func TestSyncReplacementKeepsTheOriginalImageObject(t *testing.T) {
	s := newSyncStore(t)
	first, _ := s.publishOriginalImage(t)

	next := s.pushPage(t, secondPage, true)
	require.False(t, s.uploadImage(t, next, "draft", true))
	second := s.commitSync(t)
	require.Len(t, second, 1)
	require.NotEqual(t, first, second[0].ID)
	s.requireLiveImage(t, first, "original")
	s.publishPage(t, "second")
	s.requireLiveImage(t, second[0].ID, "draft")

	assets, err := s.app.NoteAssetsByVersionID(t.Context(), first)
	require.NoError(t, err)
	require.Len(t, assets, 1)
	require.Equal(t, "image.png", assets[0].Path)
	require.Equal(t, sha256Hex("original"), assets[0].NoteAsset.Sha256Hash)
	reader, err := s.app.ReadAssetObject(t.Context(), assets[0].NoteAsset)
	require.NoError(t, err)
	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, "original", string(body))
}
