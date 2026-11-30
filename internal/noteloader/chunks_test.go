package noteloader_test

import (
	"bytes"
	"context"
	"slices"
	"sort"
	"testing"
	"unsafe"

	"trip2g/internal/mdloader"
	"trip2g/internal/model"
	"trip2g/internal/noteloader"

	"github.com/stretchr/testify/require"
)

// serveChunks answers the loader's chunk reads from rows the way the database
// does: a chunk without a vector is not listed, rows come in version and chunk
// order, and every read hands out a fresh copy of the vector bytes.
func serveChunks(env *EnvMock, rows func() []noteloader.RawNoteChunk) {
	if env.RawNoteEmbeddingsFunc == nil {
		env.RawNoteEmbeddingsFunc = func(context.Context) ([]noteloader.RawNoteEmbedding, error) { return nil, nil }
	}
	stored := func() []noteloader.RawNoteChunk {
		res := slices.DeleteFunc(slices.Clone(rows()), func(rc noteloader.RawNoteChunk) bool {
			return len(rc.Embedding) == 0
		})
		sort.Slice(res, func(i, j int) bool {
			if res[i].VersionID != res[j].VersionID {
				return res[i].VersionID < res[j].VersionID
			}
			return res[i].ChunkIndex < res[j].ChunkIndex
		})
		return res
	}
	env.RawNoteChunkKeysFunc = func(ctx context.Context) ([]noteloader.RawNoteChunkKey, error) {
		var keys []noteloader.RawNoteChunkKey
		for _, rc := range stored() {
			keys = append(keys, noteloader.RawNoteChunkKey{
				VersionID:   rc.VersionID,
				ChunkIndex:  rc.ChunkIndex,
				ModelID:     rc.ModelID,
				ContentHash: rc.ContentHash,
				Path:        rc.Path,
			})
		}
		return keys, ctx.Err()
	}
	env.RawNoteChunksByVersionIDsFunc = func(ctx context.Context, versionIDs []int64) ([]noteloader.RawNoteChunk, error) {
		var res []noteloader.RawNoteChunk
		for _, rc := range stored() {
			if slices.Contains(versionIDs, rc.VersionID) {
				rc.Embedding = bytes.Clone(rc.Embedding)
				res = append(res, rc)
			}
		}
		return res, ctx.Err()
	}
}

func chunkRow(versionID, index int64, hash string, vector ...float32) noteloader.RawNoteChunk {
	modelID := int64(1)
	return noteloader.RawNoteChunk{
		VersionID:   versionID,
		ChunkIndex:  index,
		ModelID:     &modelID,
		ContentHash: []byte(hash),
		Content:     "chunk " + hash,
		Embedding:   model.Float32SliceToBytes(vector),
		Path:        "note.md",
	}
}

// readVersionIDs lists the version ids of every chunk read after the first n.
func readVersionIDs(env *EnvMock, n int) [][]int64 {
	var res [][]int64
	for _, call := range env.RawNoteChunksByVersionIDsCalls()[n:] {
		res = append(res, call.VersionIDs)
	}
	return res
}

// freshChunks is what a loader with nothing read before publishes for the
// same database: the result every incremental read must equal.
func freshChunks(t *testing.T, rows func() []noteloader.RawNoteChunk) []model.NoteChunk {
	t.Helper()
	env := makeMinimalEnv(nil, func() bool { return false })
	serveChunks(env, rows)
	loader := noteloader.New("fresh", env, mdloader.Config{})
	require.NoError(t, loader.ReloadEmbeddings(context.Background()))
	return loader.NoteChunks()
}

// TestLoader_ReadsOnlyChangedChunks pins that a reload reads the text and
// vectors only of note versions that are new or whose chunks changed, and
// still publishes exactly what a read of every chunk would.
func TestLoader_ReadsOnlyChangedChunks(t *testing.T) {
	rows := []noteloader.RawNoteChunk{
		chunkRow(1, 0, "a0", 1, 0),
		chunkRow(1, 1, "a1", 0, 1),
		chunkRow(2, 0, "b0", 1, 1),
		chunkRow(3, 0, "c0", 0.5, 0.5),
	}
	current := func() []noteloader.RawNoteChunk { return rows }
	env := makeMinimalEnv(nil, func() bool { return false })
	serveChunks(env, current)
	loader := noteloader.New("test", env, mdloader.Config{})
	ctx := context.Background()

	steps := []struct {
		name   string
		change func()
		read   [][]int64
	}{
		{"first read", func() {}, [][]int64{{1, 2, 3}}},
		{"nothing changed", func() {}, nil},
		{"a chunk re-embedded", func() { rows[2] = chunkRow(2, 0, "b0-new", 2, 2) }, [][]int64{{2}}},
		{"a version gains a chunk", func() { rows = append(rows, chunkRow(3, 1, "c1", 3, 3)) }, [][]int64{{3}}},
		{"a new version embedded", func() { rows = append(rows, chunkRow(7, 0, "d0", 4, 4)) }, [][]int64{{7}}},
		{"a version gone", func() {
			rows = slices.DeleteFunc(rows, func(rc noteloader.RawNoteChunk) bool { return rc.VersionID == 1 })
		}, nil},
		{"a chunk dropped", func() { rows = rows[:len(rows)-2] }, [][]int64{{3}}},
	}

	for _, step := range steps {
		step.change()
		calls := len(env.RawNoteChunksByVersionIDsCalls())
		require.NoError(t, loader.ReloadEmbeddings(ctx), step.name)
		require.Equal(t, step.read, readVersionIDs(env, calls), step.name)
		require.Equal(t, freshChunks(t, current), loader.NoteChunks(), step.name)
	}
}

// TestLoader_SharesChunksAcrossLoaders pins that two loaders holding the same
// note version read its chunks once and hold one copy of its vectors, and
// that a version one of them still holds survives the other moving on.
func TestLoader_SharesChunksAcrossLoaders(t *testing.T) {
	latestRows := []noteloader.RawNoteChunk{chunkRow(1, 0, "a", 1, 0), chunkRow(2, 0, "b", 0, 1)}
	liveRows := []noteloader.RawNoteChunk{chunkRow(1, 0, "a", 1, 0), chunkRow(5, 0, "old b", 1, 1)}

	pool := noteloader.NewChunkPool()
	ctx := context.Background()

	latestEnv := makeMinimalEnv(nil, func() bool { return false })
	serveChunks(latestEnv, func() []noteloader.RawNoteChunk { return latestRows })
	latest := noteloader.New("latest", latestEnv, mdloader.Config{})
	latest.SetChunkPool(pool)

	liveEnv := makeMinimalEnv(nil, func() bool { return false })
	serveChunks(liveEnv, func() []noteloader.RawNoteChunk { return liveRows })
	live := noteloader.New("live", liveEnv, mdloader.Config{})
	live.SetChunkPool(pool)

	require.NoError(t, latest.ReloadEmbeddings(ctx))
	require.NoError(t, live.ReloadEmbeddings(ctx))
	require.Equal(t, [][]int64{{5}}, readVersionIDs(liveEnv, 0), "version 1 comes from the latest loader")

	vector := func(chunks []model.NoteChunk, versionID int64) *float32 {
		for _, c := range chunks {
			if c.VersionID == versionID {
				return unsafe.SliceData(c.Embedding)
			}
		}
		return nil
	}
	require.Same(t, vector(latest.NoteChunks(), 1), vector(live.NoteChunks(), 1))

	latestRows = []noteloader.RawNoteChunk{chunkRow(8, 0, "a, edited", 3, 3), chunkRow(2, 0, "b", 0, 1)}
	require.NoError(t, latest.ReloadEmbeddings(ctx))
	liveRows = append(liveRows, chunkRow(9, 0, "c", 2, 2))
	require.NoError(t, live.ReloadEmbeddings(ctx))
	require.Equal(t, [][]int64{{9}}, readVersionIDs(liveEnv, 1), "the live loader still holds version 1")

	require.Equal(t, freshChunks(t, func() []noteloader.RawNoteChunk { return latestRows }), latest.NoteChunks())
	require.Equal(t, freshChunks(t, func() []noteloader.RawNoteChunk { return liveRows }), live.NoteChunks())
}
