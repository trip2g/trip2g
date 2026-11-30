package main

import (
	"context"
	"sort"
	"testing"
	"unsafe"

	"trip2g/internal/db"
	"trip2g/internal/model"
	"trip2g/internal/noteloader"

	"github.com/stretchr/testify/require"
)

// allLatestChunksSQL and allLiveChunksSQL are the reads every reload made
// before it read only changed chunks: what vector search must keep seeing.
const allLatestChunksSQL = `
select nc.version_id, nc.chunk_index, nc.content, nc.embedding, np.value as path
from note_paths np
join note_versions nv on np.id = nv.path_id and np.version_count = nv.version
join note_version_chunks nc on nv.id = nc.version_id
where nc.embedding is not null and np.hidden_by is null`

const allLiveChunksSQL = `
select nc.version_id, nc.chunk_index, nc.content, nc.embedding, np.value as path
from note_paths np
join note_versions nv on np.id = nv.path_id
join release_note_versions rnv on nv.id = rnv.note_version_id
join releases r on rnv.release_id = r.id
join note_version_chunks nc on nv.id = nc.version_id
where nc.embedding is not null and r.is_live = true`

func readAllChunks(t *testing.T, a *app, query string) []model.NoteChunk {
	t.Helper()
	rows, err := a.conn.QueryContext(context.Background(), query)
	require.NoError(t, err)
	defer rows.Close()

	var chunks []model.NoteChunk
	for rows.Next() {
		var c model.NoteChunk
		var embedding []byte
		require.NoError(t, rows.Scan(&c.VersionID, &c.ChunkIndex, &c.Content, &embedding, &c.NotePath))
		if len(embedding) == 0 {
			continue
		}
		c.Embedding = model.BytesToFloat32Slice(embedding)
		chunks = append(chunks, c)
	}
	require.NoError(t, rows.Err())
	return sortedChunks(chunks)
}

func sortedChunks(chunks []model.NoteChunk) []model.NoteChunk {
	res := append([]model.NoteChunk(nil), chunks...)
	sort.Slice(res, func(i, j int) bool {
		if res[i].VersionID != res[j].VersionID {
			return res[i].VersionID < res[j].VersionID
		}
		return res[i].ChunkIndex < res[j].ChunkIndex
	})
	return res
}

func upsertChunk(t *testing.T, a *app, versionID, index int64, content string, vector ...float32) {
	t.Helper()
	modelID := int64(1)
	params := db.UpsertNoteVersionChunkParams{
		VersionID:   versionID,
		ChunkIndex:  index,
		Content:     content,
		Embedding:   model.Float32SliceToBytes(vector),
		ModelID:     &modelID,
		ContentHash: []byte(sha256Hex(content)),
	}
	require.NoError(t, a.WriteQueries.UpsertNoteVersionChunk(context.Background(), params))
}

// TestNoteChunks_MatchFullRead runs writes, embedding results, a release and a
// hidden note against a real database, reloading after each, and checks that
// both loaders publish exactly the chunks a read of every chunk returns, with
// the vectors of a version both hold stored once.
func TestNoteChunks_MatchFullRead(t *testing.T) {
	a := newSingleLoaderTestApp(t)
	a.createNoteLoaders()
	ctx := context.Background()

	userParams := db.InsertUserWithEmailParams{Email: "admin@example.com", CreatedVia: "test"}
	user, err := a.WriteQueries.InsertUserWithEmail(ctx, userParams)
	require.NoError(t, err)
	_, err = a.WriteQueries.InsertAdmin(ctx, db.InsertAdminParams{UserID: user.ID})
	require.NoError(t, err)

	a1 := insertLatestNote(t, a, "a.md", "# A\n\nfirst")
	b1 := insertLatestNote(t, a, "b.md", "# B\n\nsecond")
	c1 := insertLatestNote(t, a, "c.md", "# C\n\nthird")

	var a2 int64
	steps := []struct {
		name   string
		change func()
	}{
		{"no chunks yet", func() {}},
		{"notes embedded", func() {
			upsertChunk(t, a, a1, 0, "a one", 1, 0, 0)
			upsertChunk(t, a, a1, 1, "a two", 0, 1, 0)
			upsertChunk(t, a, b1, 0, "b one", 0, 0, 1)
			upsertChunk(t, a, c1, 0, "c one", 1, 1, 0)
		}},
		{"a release goes live", func() {
			release, releaseErr := a.WriteQueries.InsertRelease(ctx, db.InsertReleaseParams{CreatedBy: user.ID, IsLive: true})
			require.NoError(t, releaseErr)
			for _, versionID := range []int64{a1, b1} {
				params := db.InsertReleaseNoteVersionParams{ReleaseID: release.ID, NoteVersionID: versionID}
				require.NoError(t, a.WriteQueries.InsertReleaseNoteVersion(ctx, params))
			}
		}},
		{"a note is written", func() {
			a2 = insertLatestNote(t, a, "a.md", "# A\n\nfirst, edited")
		}},
		{"the new version is embedded", func() {
			upsertChunk(t, a, a2, 0, "a one, edited", 1, 0, 1)
		}},
		{"a chunk is embedded again", func() {
			upsertChunk(t, a, b1, 0, "b one, new model", 0, 1, 1)
		}},
		{"a chunk is dropped", func() {
			params := db.DeleteNoteVersionChunksBeyondParams{VersionID: a1, ChunkIndex: 0}
			require.NoError(t, a.WriteQueries.DeleteNoteVersionChunksBeyond(ctx, params))
		}},
		{"a note is hidden", func() {
			require.NoError(t, a.WriteQueries.HideNotePath(ctx, db.HideNotePathParams{HiddenBy: &user.ID, Value: "c.md"}))
		}},
	}

	options := noteloader.LoadOptions{SkipSearchIndex: true}
	for i, step := range steps {
		step.change()
		if i%2 == 0 {
			require.NoError(t, a.latestNoteLoader.Load(ctx, options), step.name)
			require.NoError(t, a.liveNoteLoader.Load(ctx, options), step.name)
		} else {
			a.reloadNoteEmbeddings()
		}

		require.Equal(t, readAllChunks(t, a, allLatestChunksSQL), sortedChunks(a.LatestNoteChunks()), step.name)
		require.Equal(t, readAllChunks(t, a, allLiveChunksSQL), sortedChunks(a.LiveNoteChunks()), step.name)
	}

	vector := func(chunks []model.NoteChunk, versionID int64) *float32 {
		for _, c := range chunks {
			if c.VersionID == versionID {
				return unsafe.SliceData(c.Embedding)
			}
		}
		return nil
	}
	require.NotNil(t, vector(a.LiveNoteChunks(), b1))
	require.Same(t, vector(a.LatestNoteChunks(), b1), vector(a.LiveNoteChunks(), b1), "b is unchanged since the release")
}
