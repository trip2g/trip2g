package noteloader_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"trip2g/internal/logger"
	"trip2g/internal/mdloader"
	"trip2g/internal/noteloader"
)

const benchVaultNotes = 1700

// benchVault generates a vault shaped like a real one: notes in folders, some
// free and some behind a subgraph, with headings, tables, code, links to other
// notes and their headings, and embeds of shared partials and other notes.
func benchVault(n int) []noteloader.RawNote {
	notes := make([]noteloader.RawNote, 0, n+20)
	for i := range n {
		notes = append(notes, noteloader.RawNote{
			Path:      "topic_" + strconv.Itoa(i%40) + "/note_" + strconv.Itoa(i) + ".md",
			PathID:    int64(i + 1),
			VersionID: int64(i + 1),
			Content:   benchNote(i, n, 0),
			CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		})
	}
	for k := range 20 {
		notes = append(notes, noteloader.RawNote{
			Path:      "_partials/_part_" + strconv.Itoa(k) + ".md",
			PathID:    int64(n + k + 1),
			VersionID: int64(n + k + 1),
			Content:   "Shared block " + strconv.Itoa(k) + " with a link to [[note_" + strconv.Itoa(k*31%n) + "]].\n",
		})
	}
	return notes
}

func benchNote(i, n, rev int) string {
	var sb strings.Builder
	sb.WriteString("---\ntitle: Note " + strconv.Itoa(i) + "\n")
	switch i % 3 {
	case 0:
		sb.WriteString("free: true\n")
	case 1:
		sb.WriteString("subgraph: sg" + strconv.Itoa(i%4) + "\n")
	}
	sb.WriteString("description: Generated note " + strconv.Itoa(i) + "\n---\n")
	sb.WriteString("# Note " + strconv.Itoa(i) + "\n\nRevision " + strconv.Itoa(rev) + ".\n\n")
	for k := range 6 {
		sb.WriteString("## Section " + strconv.Itoa(k) + "\n\n")
		sb.WriteString(strings.Repeat("Paragraph text with Кириллица, **bold** words and `code`. ", 10))
		sb.WriteString("See [[note_" + strconv.Itoa((i*7+k*13)%n) + "]] and [[note_" +
			strconv.Itoa((i+k+1)%n) + "#Section " + strconv.Itoa(k) + "]].\n\n")
		sb.WriteString("| a | b |\n|---|--:|\n| 1 | [[note_" + strconv.Itoa((i*3+k)%n) + "|alias]] |\n\n")
		sb.WriteString("- item one\n- item two with [link](https://example.com)\n\n")
		sb.WriteString("```go\nfunc f(x int) int { return x * 2 }\n```\n\n")
	}
	if i%10 == 0 {
		sb.WriteString("![[_part_" + strconv.Itoa(i%20) + "]]\n\n")
	}
	if i%25 == 0 {
		sb.WriteString("![[note_" + strconv.Itoa((i+1)%n) + "]]\n\n")
	}
	return sb.String()
}

// BenchmarkLoadAfterWrite prices one write: the vault is loaded once, then
// every iteration changes one note and reloads, the way a note update does.
//
//	go test ./internal/noteloader -run '^$' -bench LoadAfterWrite -benchmem
func BenchmarkLoadAfterWrite(b *testing.B) {
	notes := benchVault(benchVaultNotes)
	env := makeMinimalEnv(notes, func() bool { return false })
	env.LoggerFunc = func() logger.Logger { return &logger.DummyLogger{} }

	loader := noteloader.New("latest", env, mdloader.Config{})
	ctx := context.Background()
	err := loader.Load(ctx, noteloader.LoadOptions{})
	if err != nil {
		b.Fatal(err)
	}

	rev := 0
	for b.Loop() {
		rev++
		notes[0].Content = benchNote(0, benchVaultNotes, rev)
		err = loader.Load(ctx, noteloader.LoadOptions{})
		if err != nil {
			b.Fatal(err)
		}
	}
}
