package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func syncCLIEndpoint(t *testing.T, handler fasthttp.RequestHandler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := newHTTPServer(handler, time.Minute, 1<<20)
	var connections sync.WaitGroup
	server.ConnState = func(_ net.Conn, state fasthttp.ConnState) {
		switch state {
		case fasthttp.StateNew:
			connections.Add(1)
		case fasthttp.StateClosed, fasthttp.StateHijacked:
			connections.Done()
		}
	}
	served := make(chan error, 1)
	go func() {
		served <- server.Serve(ln)
	}()
	t.Cleanup(func() {
		assert.NoError(t, ln.Close())
		assert.NoError(t, <-served)
		connections.Wait()
	})
	return "http://" + ln.Addr().String() + "/_system/graphql"
}

func syncCLICommand(t *testing.T, endpoint, vault string) *exec.Cmd {
	t.Helper()
	cli := os.Getenv("TRIP2G_SYNC_CLI")
	require.True(t, filepath.IsAbs(cli), "set TRIP2G_SYNC_CLI to the absolute path of dist/trip2g-sync.mjs")
	require.FileExists(t, cli)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "node", cli, ".", "--state-file", ".state.json", "--updated-output", ".updated.json")
	cmd.Dir = vault
	cmd.Env = []string{"TRIP2G_ENDPOINT=" + endpoint, "TRIP2G_API_KEY=" + syncKey}
	return cmd
}

func runSyncCLI(t *testing.T, endpoint, vault string, exit int) string {
	t.Helper()
	cmd := syncCLICommand(t, endpoint, vault)
	output, err := cmd.CombinedOutput()
	require.NotNil(t, cmd.ProcessState, "%v", err)
	assert.Equal(t, exit, cmd.ProcessState.ExitCode(), "%s", output)
	return string(output)
}

func syncCLIBase(t *testing.T, vault string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(vault, ".state.json"))
	require.NoError(t, err)
	var state struct{ Files map[string]string }
	err = json.Unmarshal(data, &state)
	require.NoError(t, err)
	require.NotNil(t, state.Files)
	return state.Files
}

func TestAtomicSyncCLIPublishRepeatAndHide(t *testing.T) {
	s := newSyncStore(t)
	endpoint := syncCLIEndpoint(t, s.handler)
	vault := t.TempDir()
	page := filepath.Join(vault, "page.md")
	const image = "\x89PNG\r\n\x1a\n\x00\xff"
	require.NoError(t, os.WriteFile(page, []byte(firstPage), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(vault, "image.png"), []byte(image), 0600))
	runSyncCLI(t, endpoint, vault, 0)
	latest, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	require.Len(t, latest, 1)
	require.Equal(t, "page.md", latest[0].Path)
	require.Equal(t, firstPage, latest[0].Content)
	require.Equal(t, contentHash(firstPage), syncCLIBase(t, vault)["page.md"])
	s.publishPage(t, "first")
	s.requireLiveImage(t, latest[0].VersionID, image)

	repeat := runSyncCLI(t, endpoint, vault, 0)
	require.Regexp(t, `Unchanged:\s+1\b`, repeat)
	versions, err := s.app.AllNoteVersions(t.Context())
	require.NoError(t, err)
	require.Len(t, versions, 1)
	require.Equal(t, latest[0].VersionID, versions[0].ID)

	require.NoError(t, os.Remove(page))
	runSyncCLI(t, endpoint, vault, 0)
	visible, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	require.Empty(t, visible)
	require.Empty(t, syncCLIBase(t, vault))
	history, err := s.app.AllNoteVersions(t.Context())
	require.NoError(t, err)
	require.Equal(t, versions, history)
}

func (s *store) cliNotes(t *testing.T) map[string]string {
	t.Helper()
	notes, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	contents := make(map[string]string)
	for _, note := range notes {
		contents[note.Path] = note.Content
	}
	return contents
}

func (s *store) syncTwoCLINotes(t *testing.T, endpoint, vault string) map[string]string {
	t.Helper()
	original := map[string]string{"page.md": "original", "old.md": "old"}
	base := make(map[string]string)
	for path, content := range original {
		require.NoError(t, os.WriteFile(filepath.Join(vault, path), []byte(content), 0600))
		base[path] = contentHash(content)
	}
	runSyncCLI(t, endpoint, vault, 0)
	require.Equal(t, original, s.cliNotes(t))
	require.Equal(t, base, syncCLIBase(t, vault))
	return base
}

func TestAtomicSyncCLIRejectedSecondUploadPreservesBase(t *testing.T) {
	s := newSyncStore(t)
	var uploads atomic.Int32
	var accepted atomic.Bool
	endpoint := syncCLIEndpoint(t, func(ctx *fasthttp.RequestCtx) {
		if !bytes.HasPrefix(ctx.Request.Header.ContentType(), []byte("multipart/")) {
			s.handler(ctx)
			return
		}
		if uploads.Add(1) == 2 {
			ctx.Error("second upload refused", fasthttp.StatusRequestEntityTooLarge)
			return
		}
		s.handler(ctx)
		accepted.Store(bytes.Contains(ctx.Response.Body(), []byte(`"UploadNoteAssetPayload"`)))
	})
	vault := t.TempDir()
	base := s.syncTwoCLINotes(t, endpoint, vault)
	before, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	const changed = secondPage + "\n![[other.png]]\n"
	require.NoError(t, os.Remove(filepath.Join(vault, "old.md")))
	require.NoError(t, os.WriteFile(filepath.Join(vault, "page.md"), []byte(changed), 0600))
	images := map[string]string{"image.png": "first\x00", "other.png": "second\xff"}
	for name, data := range images {
		require.NoError(t, os.WriteFile(filepath.Join(vault, name), []byte(data), 0600))
	}
	runSyncCLI(t, endpoint, vault, 1)
	require.Equal(t, int32(2), uploads.Load())
	require.True(t, accepted.Load(), "first multipart upload was not accepted")
	after, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	assert.ElementsMatch(t, before, after, "committed notes after 413")
	assets, err := s.app.AllLatestNoteAssets(t.Context())
	require.NoError(t, err)
	assert.Empty(t, assets, "committed attachments after 413")
	assert.Equal(t, base, syncCLIBase(t, vault), "client base after 413")

	retry := runSyncCLI(t, endpoint, vault, 0)
	assert.Regexp(t, `To push:\s+1\b`, retry, "next run must retry the changed note")
	latest, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	require.Len(t, latest, 1)
	require.Equal(t, "page.md", latest[0].Path)
	require.Equal(t, changed, latest[0].Content)
	assert.Equal(t, map[string]string{"page.md": contentHash(changed)}, syncCLIBase(t, vault))
	versions, err := s.app.CountNoteVersions(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(3), versions, "two originals plus one completed edit")
	linked, err := s.app.NoteAssetsByVersionID(t.Context(), latest[0].VersionID)
	require.NoError(t, err)
	require.Len(t, linked, 2)
	got := make(map[string]string)
	for _, asset := range linked {
		reader, openErr := s.app.ReadAssetObject(t.Context(), asset.NoteAsset)
		require.NoError(t, openErr)
		data, readErr := io.ReadAll(reader)
		require.NoError(t, reader.Close())
		require.NoError(t, readErr)
		got[asset.Path] = string(data)
		assert.Equal(t, sha256Hex(got[asset.Path]), asset.NoteAsset.Sha256Hash)
	}
	require.Equal(t, images, got)
}

func assertSyncCLIPublished(t *testing.T, vault, path string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(vault, ".updated.json"))
	if !assert.NoError(t, err, "expected publication of %s", path) {
		return
	}
	type publishedNote struct{ Path string }
	var published []publishedNote
	err = json.Unmarshal(data, &published)
	assert.NoError(t, err)
	assert.Equal(t, []publishedNote{{Path: path}}, published)
}

type cliPause struct {
	endpoint string
	paused   chan struct{}
	resume   chan struct{}
}

func (s *store) pauseCLIAt(t *testing.T, match func(*fasthttp.RequestCtx) bool) *cliPause {
	t.Helper()
	p := &cliPause{paused: make(chan struct{}), resume: make(chan struct{})}
	var reached atomic.Bool
	p.endpoint = syncCLIEndpoint(t, func(ctx *fasthttp.RequestCtx) {
		if match(ctx) && reached.CompareAndSwap(false, true) {
			close(p.paused)
			<-p.resume
		}
		s.handler(ctx)
	})
	return p
}

func (p *cliPause) run(t *testing.T, vault string, exit int, during func(*testing.T)) {
	t.Helper()
	cmd := syncCLICommand(t, p.endpoint, vault)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Start()
	require.NoError(t, err)
	t.Run("while paused", func(t *testing.T) {
		select {
		case <-p.paused:
			during(t)
		case <-time.After(10 * time.Second):
			t.Fatal("CLI did not reach the expected request")
		}
	})
	close(p.resume)
	err = cmd.Wait()
	require.NotNil(t, cmd.ProcessState, "%v", err)
	assert.Equal(t, exit, cmd.ProcessState.ExitCode(), "%s", output.String())
}

func TestAtomicSyncCLIStaleHidePreservesBothNotes(t *testing.T) {
	s := newSyncStore(t)
	var fetched atomic.Bool
	p := s.pauseCLIAt(t, func(ctx *fasthttp.RequestCtx) bool {
		if bytes.Contains(ctx.PostBody(), []byte("query FetchServerHashes")) {
			fetched.Store(true)
		}
		return bytes.Contains(ctx.PostBody(), []byte("mutation HideNotes"))
	})
	vault := t.TempDir()
	base := s.syncTwoCLINotes(t, p.endpoint, vault)
	for path := range base {
		require.NoError(t, os.Remove(filepath.Join(vault, path)))
	}
	fetched.Store(false)
	want := map[string]string{"page.md": "competing edit", "old.md": "old"}
	p.run(t, vault, 1, func(t *testing.T) {
		require.True(t, fetched.Load(), "CLI must fetch original hashes before the competing edit")
		s.pushPage(t, want["page.md"], false)
		require.Equal(t, want, s.cliNotes(t))
	})
	assert.Equal(t, want, s.cliNotes(t))
	assert.Equal(t, base, syncCLIBase(t, vault))
}

func TestAtomicSyncCLISharedKeyCannotPublishAnotherVault(t *testing.T) {
	s := newSyncStore(t)
	p := s.pauseCLIAt(t, func(ctx *fasthttp.RequestCtx) bool {
		return bytes.HasPrefix(ctx.Request.Header.ContentType(), []byte("multipart/"))
	})
	first, second := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(first, "page.md"), []byte(firstPage), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(first, "image.png"), []byte("first"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(second, "other.md"), []byte("second"), 0600))
	p.run(t, first, 0, func(t *testing.T) {
		runSyncCLI(t, p.endpoint, second, 0)
		assertSyncCLIPublished(t, second, "other.md")
		assert.Equal(t, map[string]string{"other.md": "second"}, s.cliNotes(t))
	})
	assertSyncCLIPublished(t, first, "page.md")
	assert.Equal(t, map[string]string{"page.md": firstPage, "other.md": "second"}, s.cliNotes(t))
	assert.Equal(t, map[string]string{"page.md": contentHash(firstPage)}, syncCLIBase(t, first))
	assert.Equal(t, map[string]string{"other.md": contentHash("second")}, syncCLIBase(t, second))
	page := s.app.LatestNoteViews().PathMap["page.md"]
	require.NotNil(t, page)
	image := page.AssetReplaces["image.png"]
	require.NotNil(t, image)
	require.Equal(t, sha256Hex("first"), image.Hash)
}
