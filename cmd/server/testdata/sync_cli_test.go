package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
	go func() {
		_ = server.Serve(ln)
	}()
	t.Cleanup(func() {
		require.NoError(t, server.Shutdown())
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
	page := filepath.Join(vault, "page.md")
	require.NoError(t, os.WriteFile(page, []byte("original"), 0600))
	runSyncCLI(t, endpoint, vault, 0)
	before, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	require.Len(t, before, 1)
	base := syncCLIBase(t, vault)
	require.Equal(t, contentHash("original"), base["page.md"])

	const changed = secondPage + "\n![[other.png]]\n"
	require.NoError(t, os.WriteFile(page, []byte(changed), 0600))
	for _, name := range []string{"image.png", "other.png"} {
		require.NoError(t, os.WriteFile(filepath.Join(vault, name), []byte(name), 0600))
	}
	runSyncCLI(t, endpoint, vault, 1)
	require.Equal(t, int32(2), uploads.Load())
	require.True(t, accepted.Load(), "first multipart upload was not accepted")
	after, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	assert.Equal(t, before, after, "committed notes after 413")
	assets, err := s.app.AllLatestNoteAssets(t.Context())
	require.NoError(t, err)
	assert.Empty(t, assets, "committed attachments after 413")
	assert.Equal(t, base, syncCLIBase(t, vault), "client base after 413")

	retry := runSyncCLI(t, endpoint, vault, 0)
	assert.Regexp(t, `To push:\s+1\b`, retry, "next run must retry the changed note")
	latest, err := s.app.AllLatestNotes(t.Context())
	require.NoError(t, err)
	require.Len(t, latest, 1)
	require.Equal(t, changed, latest[0].Content)
	require.Equal(t, contentHash(changed), syncCLIBase(t, vault)["page.md"])
	linked, err := s.app.NoteAssetsByVersionID(t.Context(), latest[0].VersionID)
	require.NoError(t, err)
	require.Len(t, linked, 2)
	for _, asset := range linked {
		require.Equal(t, sha256Hex(asset.Path), asset.NoteAsset.Sha256Hash)
	}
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

func TestAtomicSyncCLISharedKeyCannotPublishAnotherVault(t *testing.T) {
	s := newSyncStore(t)
	paused := make(chan struct{})
	resume := make(chan struct{})
	var firstUpload atomic.Bool
	endpoint := syncCLIEndpoint(t, func(ctx *fasthttp.RequestCtx) {
		if bytes.HasPrefix(ctx.Request.Header.ContentType(), []byte("multipart/")) && firstUpload.CompareAndSwap(false, true) {
			close(paused)
			<-resume
		}
		s.handler(ctx)
	})
	first, second := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(first, "page.md"), []byte(firstPage), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(first, "image.png"), []byte("first"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(second, "other.md"), []byte("second"), 0600))
	latest := func(t *testing.T) map[string]string {
		t.Helper()
		notes, err := s.app.AllLatestNotes(t.Context())
		require.NoError(t, err)
		contents := make(map[string]string)
		for _, note := range notes {
			contents[note.Path] = note.Content
		}
		return contents
	}
	cmd := syncCLICommand(t, endpoint, first)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Start()
	require.NoError(t, err)
	t.Run("while first upload is paused", func(t *testing.T) {
		select {
		case <-paused:
		case <-time.After(10 * time.Second):
			t.Fatal("first CLI did not reach multipart upload")
		}
		runSyncCLI(t, endpoint, second, 0)
		assertSyncCLIPublished(t, second, "other.md")
		assert.Equal(t, map[string]string{"other.md": "second"}, latest(t))
	})
	close(resume)
	err = cmd.Wait()
	assert.NoError(t, err, "%s", output.String())
	assertSyncCLIPublished(t, first, "page.md")
	assert.Equal(t, map[string]string{"page.md": firstPage, "other.md": "second"}, latest(t))
	assert.Equal(t, map[string]string{"page.md": contentHash(firstPage)}, syncCLIBase(t, first))
	assert.Equal(t, map[string]string{"other.md": contentHash("second")}, syncCLIBase(t, second))
	page := s.app.LatestNoteViews().PathMap["page.md"]
	require.NotNil(t, page)
	image := page.AssetReplaces["image.png"]
	require.NotNil(t, image)
	require.Equal(t, sha256Hex("first"), image.Hash)
}
