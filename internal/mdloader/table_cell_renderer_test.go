package mdloader_test

import (
	"bytes"
	"strings"
	"testing"

	"trip2g/internal/logger"
	"trip2g/internal/mdloader"
	"trip2g/internal/model"

	"github.com/stretchr/testify/require"
)

// TestAlignedTableRendersTheSameEachTime pins that rendering a note leaves its
// AST as it found it: a reload renders the cached AST again, and so does the
// custom domain pass of the same load.
func TestAlignedTableRendersTheSameEachTime(t *testing.T) {
	sources := []mdloader.SourceFile{
		{Path: "table.md", PathID: 1, Content: []byte("---\nfree: true\nroute: site.test/table\n---\n| a | b |\n|:--|--:|\n| 1 | [[other]] |\n")},
		{Path: "other.md", PathID: 2, Content: []byte("---\nfree: true\nroute: site.test/elsewhere\n---\n# Other\n")},
	}
	options := mdloader.Options{Sources: sources, Log: &logger.TestLogger{}, PublicURL: "https://main.test"}
	const aligned = `<th style="text-align:right">`

	first, err := mdloader.Load(options)
	require.NoError(t, err)
	note := first.PathMap["table.md"]
	require.Equal(t, 1, strings.Count(string(note.HTML), aligned))
	require.Equal(t, 1, strings.Count(string(note.HTMLForHost("site.test")), aligned))

	options.NoteCache = func(src mdloader.SourceFile) *model.NoteView {
		old := first.PathMap[src.Path]
		if old != nil && bytes.Equal(old.Content, src.Content) {
			return old
		}
		return nil
	}
	second, err := mdloader.Load(options)
	require.NoError(t, err)
	require.Same(t, note.Ast(), second.PathMap["table.md"].Ast(), "the reload renders the cached AST")
	require.Equal(t, note.HTML, second.PathMap["table.md"].HTML)
	require.Equal(t, note.HTMLForHost("site.test"), second.PathMap["table.md"].HTMLForHost("site.test"))
}
