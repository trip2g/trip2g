package mdloader_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"trip2g/internal/logger"
	"trip2g/internal/mdloader"
)

// A share_frontmatter rule set by a patch on every note of one type works the
// same as one typed into the note, and dates come out as written.
func TestShareFrontmatterFromPatch(t *testing.T) {
	log := logger.TestLogger{}

	patch := "---\ntype: frontmatter-patch\ninclude:\n  - \"tasks/**\"\n---\n\n" +
		"```jsonnet\nif std.get(meta, 'type', '') == 'task'\n" +
		"then { share_frontmatter: ['status', 'due'] }\nelse {}\n```"

	pages, err := mdloader.Load(mdloader.Options{
		Sources: []mdloader.SourceFile{
			{Path: "_share.md", Content: []byte(patch)},
			{
				Path:    "tasks/plain.md",
				Content: []byte("---\nstatus: open\n---\nNot a task."),
			},
			{
				Path: "tasks/write-docs.md",
				Content: []byte("---\ntype: task\nstatus: open\ndue: 2026-03-01\n" +
					"budget: 1200\n---\nWrite the docs."),
			},
			{
				Path:    "notes/idea.md",
				Content: []byte("---\nstatus: draft\n---\nAn idea."),
			},
			{
				Path: "notes/typed.md",
				Content: []byte("---\nshare_frontmatter: [owner, due]\nowner: kim\n" +
					"due: 2026-04-02\nstatus: draft\n---\nTyped in."),
			},
		},
		Log: &log,
	})
	require.NoError(t, err)

	task := pages.PathMap["tasks/write-docs.md"]
	require.NotNil(t, task)
	require.Equal(t, map[string]any{"status": "open", "due": "2026-03-01"}, task.SharedFrontmatter())

	plain := pages.PathMap["tasks/plain.md"]
	require.NotNil(t, plain)
	require.Nil(t, plain.SharedFrontmatter())

	idea := pages.PathMap["notes/idea.md"]
	require.NotNil(t, idea)
	require.Nil(t, idea.SharedFrontmatter())

	typed := pages.PathMap["notes/typed.md"]
	require.NotNil(t, typed)
	require.Equal(t, map[string]any{"owner": "kim", "due": "2026-04-02"}, typed.SharedFrontmatter())
}
