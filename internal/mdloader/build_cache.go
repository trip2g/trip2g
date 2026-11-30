package mdloader

import (
	"html/template"
	"maps"
	"slices"
	"sync"

	"trip2g/internal/model"

	"github.com/yuin/goldmark/ast"
	"go.abhg.dev/goldmark/wikilink"
)

// BuildCache keeps what a Load computed for each note, so the next Load
// redoes only the notes whose result can have changed.
//
// Two results are kept per note:
//
//   - the note as finishPage left it (patched frontmatter, permalink,
//     headings and the other metadata). It depends only on the note itself,
//     so it is reused when the note parsed to the same AST (NoteCache hit),
//     with the same path, assets and load settings;
//   - its rendered HTML and free HTML, with every answer the render got from
//     other notes: where a link's heading anchor points, the class and
//     data-pid of a link, what an embed inlines. The HTML is reused only when
//     the note is reused as above and every one of those answers is the same
//     in the new load. That is what re-renders the notes that link to or
//     embed a changed, renamed, added or deleted note, and nothing else.
//
// Each Load keeps only the notes it loaded. A nil cache disables reuse.
type BuildCache struct {
	mu       sync.Mutex
	settings buildSettings
	entries  map[string]*builtNote
}

// NewBuildCache returns an empty cache.
func NewBuildCache() *BuildCache {
	return &BuildCache{entries: map[string]*builtNote{}}
}

// buildSettings is everything outside the notes that a note's metadata or HTML
// can depend on. A change drops every entry.
type buildSettings struct {
	config        Config
	publicURL     string
	patchSetHash  string
	requireSignin map[string]bool
}

func (s buildSettings) equal(other buildSettings) bool {
	return s.config == other.config &&
		s.publicURL == other.publicURL &&
		s.patchSetHash == other.patchSetHash &&
		maps.Equal(s.requireSignin, other.requireSignin)
}

type builtNote struct {
	doc    ast.Node
	pathID int64
	assets map[string]*model.NoteAssetReplace

	// page is the note as finishPage returned it, with its per-load maps
	// left out (see reusePage).
	page model.NoteView

	links       []*wikilink.Node
	foundAssets map[string]struct{}
	firstImage  *string

	render *renderedNote
}

type renderedNote struct {
	resolvedLinks map[string]string
	probes        []renderProbe

	html          template.HTML
	freeHTML      template.HTML
	warningsAdded []model.NoteWarning
}

type probeKind int

const (
	probeAnchor probeKind = iota
	probeLinkAttrs
	probeEmbed
)

// renderProbe is one answer a render got from outside the note it renders.
type renderProbe struct {
	kind    probeKind
	link    *wikilink.Node
	dest    string
	preview bool

	result string
	html   template.HTML
}

// begin starts a Load: it drops every entry when the settings changed and
// returns the entries of the previous Load. The caller holds c.mu.
func (c *BuildCache) begin(settings buildSettings) map[string]*builtNote {
	prev := c.entries
	if !c.settings.equal(settings) {
		prev = map[string]*builtNote{}
	}
	c.settings = settings
	c.entries = make(map[string]*builtNote, len(prev))
	return prev
}

func (b *builtNote) matches(src SourceFile, doc ast.Node) bool {
	if b.doc != doc || b.pathID != src.PathID || len(b.assets) != len(src.Assets) {
		return false
	}
	for path, asset := range src.Assets {
		prev, ok := b.assets[path]
		if !ok || (prev == nil) != (asset == nil) || (asset != nil && *prev != *asset) {
			return false
		}
	}
	return true
}

func newBuiltNote(src SourceFile, doc ast.Node, page *model.NoteView) *builtNote {
	b := &builtNote{
		doc:    doc,
		pathID: src.PathID,
		assets: src.Assets,
		page:   *page,
		links:  collectWikilinks(doc),
	}
	b.page.InLinks = nil
	b.page.Subgraphs = nil
	b.page.Assets = nil
	b.page.ResolvedLinks = nil
	b.page.PartialRenderer = nil
	b.page.Warnings = slices.Clone(page.Warnings)
	return b
}

// reusePage returns a fresh copy of the note finishPage built in the previous
// Load. Every map a later step of Load writes is new, so the previous snapshot
// stays as it was published.
func (ldr *loader) reusePage(b *builtNote, src SourceFile) *model.NoteView {
	pp := b.page
	pp.Content = src.Content
	pp.AssetReplaces = src.Assets
	pp.InLinks = make(map[string]struct{})
	pp.Subgraphs = make(map[string]*model.NoteSubgraph)
	pp.Assets = make(map[string]struct{})
	pp.ResolvedLinks = make(map[string]string)
	pp.Warnings = slices.Clone(b.page.Warnings)

	partialRenderer := &PartialRenderer{md: ldr.md, resolver: ldr.linkResolver}
	partialRenderer.SetContent(b.doc, src.Content)
	partialRenderer.SetPage(&pp)
	pp.PartialRenderer = partialRenderer

	return &pp
}

// hasVolatileCharts reports whether the note renders rows fetched outside the
// vault, which can change between loads with no note changing.
func hasVolatileCharts(p *model.NoteView) bool {
	for _, chart := range p.Charts {
		if chart.Data.Source == model.ChartSourceURL || chart.Data.Source == model.ChartSourceInternal {
			return true
		}
	}
	return false
}
