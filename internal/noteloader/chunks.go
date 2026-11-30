package noteloader

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"trip2g/internal/model"
)

// chunkBatchSize bounds the version ids one RawNoteChunksByVersionIDs call
// gets, well under SQLite's limit on bound parameters.
const chunkBatchSize = 500

// chunkKey is what tells a stored chunk apart without reading its text and
// vector: the embedding job rewrites a chunk only under a new content hash or
// model.
type chunkKey struct {
	index    int64
	modelID  int64
	hasModel bool
	hash     string
	path     string
}

func (k chunkKey) matches(row RawNoteChunkKey) bool {
	return k.index == row.ChunkIndex &&
		k.hasModel == (row.ModelID != nil) &&
		(row.ModelID == nil || k.modelID == *row.ModelID) &&
		k.hash == string(row.ContentHash) &&
		k.path == row.Path
}

func newChunkKey(index int64, modelID *int64, hash []byte, path string) chunkKey {
	key := chunkKey{index: index, hash: string(hash), path: path}
	if modelID != nil {
		key.modelID = *modelID
		key.hasModel = true
	}
	return key
}

// versionChunks is the chunks of one note version as loaded from the DB. It is
// never modified after it is built, so loaders and snapshots share it.
type versionChunks struct {
	keys   []chunkKey
	chunks []model.NoteChunk
}

// matches reports whether rows list exactly the chunks v was read with.
func (v *versionChunks) matches(rows []RawNoteChunkKey) bool {
	if len(rows) != len(v.keys) {
		return false
	}
	for i, row := range rows {
		if !v.keys[i].matches(row) {
			return false
		}
	}
	return true
}

// ChunkPool lets loaders that hold the same note version share one copy of its
// chunks and vectors: the latest and the live loader hold the same version of
// every note that did not change since the last release.
//
// ChunkPool is safe for concurrent use.
type ChunkPool struct {
	mu       sync.Mutex
	versions map[int64]*pooledVersion
}

type pooledVersion struct {
	chunks  *versionChunks
	holders map[*Loader]struct{}
}

// NewChunkPool returns an empty pool.
func NewChunkPool() *ChunkPool {
	return &ChunkPool{versions: map[int64]*pooledVersion{}}
}

func (p *ChunkPool) find(versionID int64, rows []RawNoteChunkKey) *versionChunks {
	p.mu.Lock()
	defer p.mu.Unlock()

	pooled, ok := p.versions[versionID]
	if !ok || !pooled.chunks.matches(rows) {
		return nil
	}
	return pooled.chunks
}

// hold records that holder now holds exactly versions, and forgets the
// versions no loader holds any more. A copy of a version other than the pooled
// one replaces it: it was usually read later. When it was not, find still
// hands out only a copy whose keys match the database.
func (p *ChunkPool) hold(holder *Loader, versions map[int64]*versionChunks) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for id, pooled := range p.versions {
		if versions[id] == pooled.chunks {
			continue
		}
		delete(pooled.holders, holder)
		if len(pooled.holders) == 0 {
			delete(p.versions, id)
		}
	}

	for id, chunks := range versions {
		pooled, ok := p.versions[id]
		if !ok || pooled.chunks != chunks {
			pooled = &pooledVersion{chunks: chunks, holders: map[*Loader]struct{}{}}
			p.versions[id] = pooled
		}
		pooled.holders[holder] = struct{}{}
	}
}

// refreshChunks brings the loader's chunks in line with the DB, reading the
// text and vectors only of the note versions whose chunks it does not hold
// yet, or that changed since. It returns the chunks in version id and chunk
// index order.
func (l *Loader) refreshChunks(ctx context.Context) ([]model.NoteChunk, error) {
	rows, err := l.env.RawNoteChunkKeys(ctx)
	if err != nil {
		return nil, err
	}

	var order []int64
	next := make(map[int64]*versionChunks, len(l.chunkVersions))
	var missing []int64
	for start := 0; start < len(rows); {
		id := rows[start].VersionID
		end := start + 1
		for end < len(rows) && rows[end].VersionID == id {
			end++
		}
		version := rows[start:end]
		start = end

		order = append(order, id)
		if held, ok := l.chunkVersions[id]; ok && held.matches(version) {
			next[id] = held
			continue
		}
		if pooled := l.chunkPool.find(id, version); pooled != nil {
			next[id] = pooled
			continue
		}
		missing = append(missing, id)
	}

	for batch := range slices.Chunk(missing, chunkBatchSize) {
		raw, fetchErr := l.env.RawNoteChunksByVersionIDs(ctx, batch)
		if fetchErr != nil {
			return nil, fmt.Errorf("failed to read chunks of %d note versions: %w", len(batch), fetchErr)
		}
		for id, chunks := range buildVersionChunks(raw) {
			next[id] = chunks
		}
	}

	l.chunkVersions = next
	l.chunkPool.hold(l, next)

	var chunks []model.NoteChunk
	for _, id := range order {
		if held, ok := next[id]; ok {
			chunks = append(chunks, held.chunks...)
		}
	}

	l.log.Debug("chunks loaded", "count", len(chunks), "versions_read", len(missing))
	return chunks, nil
}

// buildVersionChunks converts chunk rows to model.NoteChunk, deserializing the
// raw float32 LE bytes into []float32, grouped by note version.
func buildVersionChunks(raw []RawNoteChunk) map[int64]*versionChunks {
	versions := map[int64]*versionChunks{}
	for _, rc := range raw {
		if len(rc.Embedding) == 0 {
			continue
		}
		held, ok := versions[rc.VersionID]
		if !ok {
			held = &versionChunks{}
			versions[rc.VersionID] = held
		}
		held.keys = append(held.keys, newChunkKey(rc.ChunkIndex, rc.ModelID, rc.ContentHash, rc.Path))
		held.chunks = append(held.chunks, model.NoteChunk{
			VersionID:  rc.VersionID,
			ChunkIndex: int(rc.ChunkIndex),
			Content:    rc.Content,
			Embedding:  model.BytesToFloat32Slice(rc.Embedding),
			NotePath:   rc.Path,
		})
	}
	return versions
}
