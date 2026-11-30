package noteloader

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestChunkPool_ForgetsVersionsNoLoaderHolds pins that the pool keeps a
// version exactly as long as some loader holds it.
func TestChunkPool_ForgetsVersionsNoLoaderHolds(t *testing.T) {
	pool := NewChunkPool()
	latest, live := &Loader{}, &Loader{}
	a, b, c := &versionChunks{}, &versionChunks{}, &versionChunks{}
	pooled := func() []int64 {
		return slices.Sorted(maps.Keys(pool.versions))
	}

	pool.hold(latest, map[int64]*versionChunks{1: a, 2: b})
	pool.hold(live, map[int64]*versionChunks{1: a})
	require.Equal(t, []int64{1, 2}, pooled())

	pool.hold(latest, map[int64]*versionChunks{2: b, 3: c})
	require.Equal(t, []int64{1, 2, 3}, pooled(), "the live loader still holds 1")
	require.Same(t, a, pool.find(1, nil), "a holds no chunks, like the rows asked for")

	pool.hold(live, map[int64]*versionChunks{})
	require.Equal(t, []int64{2, 3}, pooled())

	pool.hold(latest, map[int64]*versionChunks{})
	require.Empty(t, pooled())
}
