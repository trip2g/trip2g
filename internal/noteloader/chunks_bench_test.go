package noteloader_test

import (
	"context"
	"math/rand/v2"
	"strconv"
	"testing"

	"trip2g/internal/logger"
	"trip2g/internal/mdloader"
	"trip2g/internal/noteloader"
)

const (
	benchChunkNotes      = 1700
	benchChunksPerNote   = 5
	benchChunkDimensions = 1024
)

func benchChunkRows(versionID int64, path string, rng *rand.Rand) []noteloader.RawNoteChunk {
	rows := make([]noteloader.RawNoteChunk, benchChunksPerNote)
	for i := range rows {
		vector := make([]float32, benchChunkDimensions)
		for d := range vector {
			vector[d] = rng.Float32()
		}
		rows[i] = chunkRow(versionID, int64(i), path+"#"+strconv.Itoa(i)+"@"+strconv.FormatInt(versionID, 10), vector...)
		rows[i].Path = path
	}
	return rows
}

// BenchmarkChunksAfterWrite prices the chunk reads of one write on a vault of
// 1700 notes with 5 chunks of 1024 dimensions each: the latest loader reloads
// after the write, then the embedding job's signal reloads the latest and the
// live loader once the new version is embedded. Notes are tiny so that their
// rendering does not hide the chunk reads.
//
//	go test ./internal/noteloader -run '^$' -bench ChunksAfterWrite -benchmem
func BenchmarkChunksAfterWrite(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 2))
	notes := make([]noteloader.RawNote, benchChunkNotes)
	var latestRows []noteloader.RawNoteChunk
	for i := range notes {
		path := "note_" + strconv.Itoa(i) + ".md"
		notes[i] = noteloader.RawNote{Path: path, PathID: int64(i + 1), VersionID: int64(i + 1), Content: "# Note " + strconv.Itoa(i)}
		latestRows = append(latestRows, benchChunkRows(int64(i+1), path, rng)...)
	}
	liveRows := latestRows

	pool := noteloader.NewChunkPool()
	newLoader := func(version string, notes []noteloader.RawNote, rows *[]noteloader.RawNoteChunk) *noteloader.Loader {
		env := makeMinimalEnv(notes, func() bool { return false })
		env.LoggerFunc = func() logger.Logger { return &logger.DummyLogger{} }
		serveChunks(env, func() []noteloader.RawNoteChunk { return *rows })
		loader := noteloader.New(version, env, mdloader.Config{})
		loader.SetChunkPool(pool)
		return loader
	}
	latest := newLoader("latest", notes, &latestRows)
	live := newLoader("live", append([]noteloader.RawNote(nil), notes...), &liveRows)

	ctx := context.Background()
	options := noteloader.LoadOptions{SkipSearchIndex: true}
	if err := latest.Load(ctx, options); err != nil {
		b.Fatal(err)
	}
	if err := live.Load(ctx, options); err != nil {
		b.Fatal(err)
	}

	nextVersion := int64(benchChunkNotes)
	for b.Loop() {
		nextVersion++
		notes[0].VersionID = nextVersion
		notes[0].Content = "# Note 0, revision " + strconv.FormatInt(nextVersion, 10)
		if err := latest.Load(ctx, options); err != nil {
			b.Fatal(err)
		}

		rows := append(benchChunkRows(nextVersion, notes[0].Path, rng), latestRows[benchChunksPerNote:]...)
		latestRows = rows
		for _, loader := range []*noteloader.Loader{latest, live} {
			if err := loader.ReloadEmbeddings(ctx); err != nil {
				b.Fatal(err)
			}
		}
	}

	if len(latest.NoteChunks()) != benchChunkNotes*benchChunksPerNote {
		b.Fatalf("latest holds %d chunks", len(latest.NoteChunks()))
	}
}
