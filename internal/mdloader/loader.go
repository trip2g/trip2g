package mdloader

import (
	"bytes"
	"fmt"
	"html/template"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"trip2g/internal/enclavefix"
	"trip2g/internal/frontmatterpatch"
	"trip2g/internal/image"
	"trip2g/internal/jsonneteval"
	"trip2g/internal/logger"
	"trip2g/internal/mdloader/callout"
	"trip2g/internal/mdloader/highlight"
	"trip2g/internal/mdloader/obsidiancomments"
	"trip2g/internal/model"
	"trip2g/internal/obsidiancanvas"

	enclavecore "github.com/quailyquaily/goldmark-enclave/core"

	"github.com/yuin/goldmark"
	meta "github.com/yuin/goldmark-meta"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"
)

// SourceFile represents a markdown file.
type SourceFile struct {
	Path      string
	PathID    int64
	VersionID int64
	Content   []byte
	CreatedAt time.Time
	// local file path -> remote file path
	// empty means the file is missing
	Assets map[string]*model.NoteAssetReplace
}

type loader struct {
	nvs *model.NoteViews
	md  goldmark.Markdown
	log logger.Logger

	linkResolver *myLinkResolver

	domainRenderer *domainRenderer

	config Config

	noteCache func(source SourceFile) *model.NoteView

	// publicURL is the main domain base URL used for cross-domain link resolution.
	publicURL string

	frontmatterPatches []frontmatterpatch.CompiledPatch
	jsonnetVM          *jsonneteval.VM

	// patchCache memoizes frontmatter-patch results across reloads (optional).
	// patchSetHash identifies the merged patch set for this Load and is the
	// cache's coarse invalidation key.
	patchCache   *frontmatterpatch.ResultCache
	patchSetHash string

	validate      bool
	validateCache *ValidateCache

	// prevBuilt holds the previous Load's results; built maps each note of
	// this Load to its BuildCache entry. Both are nil without a BuildCache.
	buildCache *BuildCache
	prevBuilt  map[string]*builtNote
	built      map[*model.NoteView]*builtNote
}

type Config struct {
	FreeParagraphs         int // Default number of free paragraphs from config
	SoftWraps              bool
	URLNormalizationMethod model.URLNormalizationMethod
	WikilinkResolution     model.WikilinkResolution
}

type Options struct {
	Sources []SourceFile
	Log     logger.Logger
	Version string
	Config  Config

	// PublicURL is the main domain base URL (e.g. "https://trip2g.com").
	// Used by domain-aware link resolution: links from custom-domain notes to
	// notes without a route on that domain are rendered as full main-domain URLs.
	// Empty string disables this behavior (links fall back to canonical permalink).
	PublicURL string

	// NoteCache returns cached NoteView if content hasn't changed, nil otherwise
	NoteCache func(source SourceFile) *model.NoteView

	FrontmatterPatches []frontmatterpatch.CompiledPatch

	// ChartData supplies cached rows for url/internal datachart sources. Nil is
	// fine — those charts then render a loader.
	ChartData ChartDataProvider

	// PatchCache memoizes frontmatter-patch results across Load calls. Optional;
	// when nil, patches are applied directly (uncached). Reuse the same instance
	// across reloads for the cache to help (it persists alongside the note cache).
	PatchCache *frontmatterpatch.ResultCache

	// Validate runs the validators notes list in their "validate" frontmatter.
	// Off by default: only a loader whose warnings someone reads should pay for it.
	Validate bool

	// ValidateCache keeps validator results across Load calls. Optional; reuse
	// the same instance across reloads.
	ValidateCache *ValidateCache

	// RequireSigninSubgraphs names the subgraphs any signed-in user may read.
	// Embed access is decided while rendering, so the flag must be known
	// before it.
	RequireSigninSubgraphs map[string]bool

	// BuildCache reuses the metadata and HTML of notes the change did not
	// reach. Optional; reuse the same instance across reloads, together with
	// NoteCache: a note is reused only when NoteCache returned its AST.
	BuildCache *BuildCache
}

// Load transforms markdown files into pages.
func Load(options Options) (*model.NoteViews, error) {
	ldr := &loader{
		log: options.Log,
		nvs: model.NewNoteViews(),

		config:    options.Config,
		noteCache: options.NoteCache,
		publicURL: strings.TrimRight(options.PublicURL, "/"),

		linkResolver: &myLinkResolver{},
	}

	ldr.nvs.Version = options.Version
	ldr.nvs.WikilinkResolution = options.Config.WikilinkResolution
	ldr.linkResolver.nvs = ldr.nvs
	ldr.linkResolver.log = options.Log
	ldr.linkResolver.chartData = options.ChartData

	ldr.frontmatterPatches = options.FrontmatterPatches
	ldr.patchCache = options.PatchCache
	ldr.validate = options.Validate
	ldr.validateCache = options.ValidateCache

	renderOptions := []renderer.Option{
		renderer.WithNodeRenderers(util.Prioritized(&chartRenderer{resolver: ldr.linkResolver}, 197)),
		renderer.WithNodeRenderers(util.Prioritized(&linkRenderer{resolver: ldr.linkResolver, nvs: ldr.nvs}, 198)),
		renderer.WithNodeRenderers(util.Prioritized(newImageRenderer(ldr.linkResolver), 199)),
		renderer.WithNodeRenderers(util.Prioritized(&headingRenderer{}, 200)),
		renderer.WithNodeRenderers(util.Prioritized(newTableCellRenderer(), 201)),
	}

	if !options.Config.SoftWraps {
		renderOptions = append(renderOptions, html.WithHardWraps())
	}

	ldr.md = goldmark.New(
		goldmark.WithParserOptions(parser.WithAttribute()),
		goldmark.WithRendererOptions(renderOptions...),
		goldmark.WithExtensions(
			highlight.Highlight,
			callout.Extension,
			&wikilink.Extender{
				Resolver: ldr.linkResolver,
			},
			extension.GFM,
			enclavefix.New(&enclavecore.Config{}),
			meta.Meta,
			obsidiancomments.ObsidianComments,
		),
	)

	ldr.domainRenderer = &domainRenderer{
		nvs:       ldr.nvs,
		md:        ldr.md,
		resolver:  ldr.linkResolver,
		log:       options.Log,
		publicURL: ldr.publicURL,
	}

	// Step 1a: register raw (non-markdown) files without any parsing or rendering.
	// .canvas (JSON) and .base (YAML) are stored as-is; no wikilink scanning, no permalink generation.
	mdSources := options.Sources[:0:0]
	for _, src := range options.Sources {
		if isRawFile(src.Path) {
			ldr.registerRawFile(src)
		} else {
			mdSources = append(mdSources, src)
		}
	}

	// Step 1: parse all sources → AST + rawMeta.
	parsed := make([]*parsedSource, 0, len(mdSources))
	for _, src := range mdSources {
		ps := ldr.parseSource(src)
		parsed = append(parsed, ps)
	}

	// Step 2: collect vault patches, merge with DB patches, prepare the VM + hash.
	ldr.collectAndMergePatches(parsed)

	if options.BuildCache != nil {
		options.BuildCache.mu.Lock()
		defer options.BuildCache.mu.Unlock()

		ldr.buildCache = options.BuildCache
		ldr.prevBuilt = options.BuildCache.begin(buildSettings{
			config:        options.Config,
			publicURL:     ldr.publicURL,
			patchSetHash:  ldr.patchSetHash,
			requireSignin: options.RequireSigninSubgraphs,
		})
		ldr.built = make(map[*model.NoteView]*builtNote, len(parsed))
	}

	// Step 2b: collect layout section files (header/footer/sidebar with glob patterns).
	for _, ps := range parsed {
		entries := parseLayoutSections(ps.rawMeta, ps.src.Path)
		if len(entries) > 0 {
			ldr.nvs.LayoutSections = append(ldr.nvs.LayoutSections, entries...)
		}
	}

	// Step 3: finish all pages (apply patches, render, extract metadata).
	for _, ps := range parsed {
		page, err := ldr.buildPage(ps)
		if err != nil {
			return nil, fmt.Errorf("failed to load page: %w (%s)", err, ps.src.Path)
		}

		if ps.patchError != "" {
			page.AddWarning(model.NoteWarningWarning, "vault patch: %s", ps.patchError)
		}

		page.PathID = ps.src.PathID
		page.VersionID = ps.src.VersionID
		page.VersionCreatedAt = ps.src.CreatedAt
		page.CreatedAt = ps.src.CreatedAt
		page.ExtractCreatedAt(time.UTC)

		ldr.nvs.RegisterNote(page)
	}

	ldr.buildBasenameIndex()
	ldr.buildNameIndex()

	ldr.extractInLinks()

	ldr.resolveLangRedirects()

	if ldr.validate {
		ldr.validateNotes()
	}

	// Subgraphs before rendering: link classes read note.Subgraphs, and
	// request-time renders (partials, lazy domain HTML) see them filled.
	ldr.nvs.ExtractSubgraphs()

	for name, subgraph := range ldr.nvs.Subgraphs {
		subgraph.RequireSignin = options.RequireSigninSubgraphs[name]
	}

	err := ldr.generatePageHTMLs()
	if err != nil {
		return nil, fmt.Errorf("failed to generate static pages: %w", err)
	}

	ldr.generateDomainHTMLs()

	ldr.nvs.ExtractNoteList()
	ldr.nvs.ExtractMCPFederationNotes()

	err = ldr.findAssets()
	if err != nil {
		return nil, fmt.Errorf("failed to find assets: %w", err)
	}

	return ldr.nvs, nil
}

// isRawFile returns true for file types that must be stored as raw bytes
// without markdown parsing, wikilink scanning, or permalink generation.
func isRawFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".canvas" || ext == ".base" || ext == ".excalidraw"
}

// registerRawFile registers a .canvas or .base source as a NoteView with raw content,
// bypassing the entire markdown pipeline.
func (ldr *loader) registerRawFile(src SourceFile) {
	nv := &model.NoteView{
		Path:            src.Path,
		PathID:          src.PathID,
		VersionID:       src.VersionID,
		CreatedAt:       src.CreatedAt,
		Content:         src.Content,
		InLinks:         make(map[string]struct{}),
		Subgraphs:       make(map[string]*model.NoteSubgraph),
		Assets:          make(map[string]struct{}),
		ResolvedLinks:   make(map[string]string),
		AssetReplaces:   src.Assets,
		RawMeta:         map[string]interface{}{},
		OriginalRawMeta: map[string]interface{}{},
	}
	// Parse canvas JSON at load time so handlers can use the struct directly.
	if strings.HasSuffix(strings.ToLower(src.Path), ".canvas") {
		canvas, err := obsidiancanvas.Parse(src.Content)
		if err != nil {
			ldr.log.Warn("canvas parse failed", "path", src.Path, "error", err)
		} else {
			nv.Canvas = canvas
		}
	}

	// Use path as permalink (preserving extension so callers can look up by path).
	nv.Permalink = "/" + src.Path
	nv.PermalinkOriginal = nv.Permalink
	ldr.nvs.RegisterNote(nv)
}

func (ldr *loader) markAsset(p *model.NoteView, dest []byte) {
	d := string(dest)

	p.Assets[d] = struct{}{}

	if p.FirstImage == nil && image.IsMediaExtension(d) {
		p.FirstImage = &d
	}
}

func (ldr *loader) findAssets() error {
	// PathMap: Map holds each note again under every alias URL.
	for id, p := range ldr.nvs.PathMap {
		if p.Ast() == nil {
			continue // raw file (e.g. .canvas, .base) — no AST to walk
		}
		entry := ldr.built[p]
		if entry != nil && entry.foundAssets != nil {
			p.Assets = entry.foundAssets
			p.FirstImage = entry.firstImage
			continue
		}

		err := ldr.markASTAssets(p)
		if err != nil {
			return fmt.Errorf("failed to walk AST: %w %s", err, id)
		}

		ldr.markChartAssets(p)

		if entry != nil {
			entry.foundAssets = p.Assets
			entry.firstImage = p.FirstImage
		}
	}

	return nil
}

func (ldr *loader) markASTAssets(p *model.NoteView) error {
	return ast.Walk(p.Ast(), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}

		switch n.Kind() {
		case wikilink.Kind:
			wl, ok := n.(*wikilink.Node)
			if ok && wl.Embed && image.IsMediaExtension(string(wl.Target)) {
				ldr.markAsset(p, wl.Target)
			}

		case ast.KindLink:
			l, ok := n.(*ast.Link)
			if ok && l.Destination != nil {
				url := string(l.Destination)

				// Skip external URLs (http://, https://, //)
				if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "//") {
					break
				}

				// Skip markdown links
				if strings.HasSuffix(url, ".md") {
					break
				}

				// Only mark as asset if it has a media extension (e.g., .png, .jpg)
				// This avoids treating navigation links like [Home](/) as assets
				if !image.IsMediaExtension(url) {
					break
				}

				// Mark as asset (local file)
				ldr.markAsset(p, l.Destination)
			}

		// envclare replace KindImage by their own KindEnclave node
		case enclavecore.KindEnclave:
			e, ok := n.(*enclavecore.Enclave)
			if ok {
				target := string(e.Image.Destination)

				// Skip external URLs
				if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "//") {
					break
				}

				// ignore youtube and other embeded links
				if image.IsMediaExtension(target) {
					ldr.markAsset(p, e.Image.Destination)
				}
			}

		case ast.KindImage:
			i, ok := n.(*ast.Image)
			if ok && i.Destination != nil {
				dest := string(i.Destination)

				// Skip external URLs (http://, https://, //)
				if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "//") {
					break
				}

				ldr.markAsset(p, i.Destination)
			}
		}

		return ast.WalkContinue, nil
	})
}

// markChartAssets marks assets referenced by datachart `frontmatter` sources.
// Their [[links]] live in frontmatter (not the body AST), so findAssets' walk
// misses them; marking here gets them uploaded by the plugin and resolvable.
func (ldr *loader) markChartAssets(p *model.NoteView) {
	for _, chart := range p.Charts {
		if chart.Data.Source != model.ChartSourceFrontmatter {
			continue
		}
		if target := wikilinkTargetFromMeta(p.RawMeta[chart.Data.Ref]); target != "" {
			ldr.markAsset(p, []byte(target))
		}
	}
}

func (ldr *loader) generatePageHTMLs() error {
	ldr.linkResolver.embedRendering = make(map[*model.NoteView]bool)
	defer func() { ldr.linkResolver.embedRendering = nil }()

	// PathMap holds unique notes (Map has duplicates under different URLs).
	// Sorted so which side of an embed cycle gets the warning is stable.
	paths := make([]string, 0, len(ldr.nvs.PathMap))
	for path := range ldr.nvs.PathMap {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	for _, path := range paths {
		err := ldr.generatePageHTMLWithEmbeds(ldr.nvs.PathMap[path])
		if err != nil {
			return err
		}
	}

	return nil
}

// generatePageHTMLWithEmbeds renders the notes p embeds before p itself, so
// renderEmbed can copy their finished HTML. A note reached again while still
// in progress is an embed cycle; renderEmbed reports it.
func (ldr *loader) generatePageHTMLWithEmbeds(p *model.NoteView) error {
	if p.Ast() == nil {
		return nil // raw file (e.g. .canvas, .base) — no HTML to generate
	}
	if _, seen := ldr.linkResolver.embedRendering[p]; seen {
		return nil
	}
	ldr.linkResolver.embedRendering[p] = true

	deps, err := ldr.embeddedNotes(p)
	if err != nil {
		return fmt.Errorf("failed to find embeds: %w (%s)", err, p.Path)
	}

	for _, dep := range deps {
		err = ldr.generatePageHTMLWithEmbeds(dep)
		if err != nil {
			return err
		}
	}

	err = ldr.generatePageHTML(p)
	if err != nil {
		return fmt.Errorf("failed to generate page: %w (%s)", err, p.Path)
	}
	ldr.linkResolver.embedRendering[p] = false

	return nil
}

// embeddedNotes returns the notes p embeds with ![[...]], resolved the same
// way renderEmbed resolves them.
func (ldr *loader) embeddedNotes(p *model.NoteView) ([]*model.NoteView, error) {
	prev := ldr.linkResolver.currentPage
	ldr.linkResolver.currentPage = p
	defer func() { ldr.linkResolver.currentPage = prev }()

	seen := make(map[*model.NoteView]struct{})
	var notes []*model.NoteView
	for _, link := range ldr.wikilinks(p) {
		if !link.Embed || resolveAsImage(link) {
			continue
		}
		dest, err := ldr.linkResolver.ResolveWikilink(link)
		if err != nil {
			return nil, err
		}
		note := ldr.nvs.GetByPath(removeVersion(string(dest)))
		if note == nil {
			continue
		}
		if _, dup := seen[note]; !dup {
			seen[note] = struct{}{}
			notes = append(notes, note)
		}
	}

	sort.Slice(notes, func(i, j int) bool { return notes[i].Path < notes[j].Path })
	return notes, nil
}

// shouldWarnEmptyHTML reports whether empty rendered HTML is a real bug
// signature. A note whose AST has no children is genuinely body-less (e.g.
// pure frontmatter feeding a widget or a custom Jet layout) — empty HTML is
// correct there and not worth a warning. Only warn when the AST had actual
// content yet still rendered empty, since goldmark-meta already strips the
// frontmatter node before this check runs.
func shouldWarnEmptyHTML(doc ast.Node) bool {
	return doc != nil && doc.HasChildren()
}

// buildPage runs finishPage, or reuses its result from the previous Load.
func (ldr *loader) buildPage(ps *parsedSource) (*model.NoteView, error) {
	if ldr.buildCache == nil {
		return ldr.finishPage(ps)
	}

	prev, ok := ldr.prevBuilt[ps.src.Path]
	if ok && prev.matches(ps.src, ps.doc) {
		page := ldr.reusePage(prev, ps.src)
		ldr.buildCache.entries[ps.src.Path] = prev
		ldr.built[page] = prev
		return page, nil
	}

	page, err := ldr.finishPage(ps)
	if err != nil {
		return nil, err
	}

	entry := newBuiltNote(ps.src, ps.doc, page)
	ldr.buildCache.entries[ps.src.Path] = entry
	ldr.built[page] = entry
	return page, nil
}

// reuseRender copies p's HTML from the previous Load when p is the same note
// and every answer its render got from other notes is the same now.
func (ldr *loader) reuseRender(p *model.NoteView, prev *renderedNote) bool {
	if !maps.Equal(prev.resolvedLinks, p.ResolvedLinks) {
		return false
	}

	ldr.linkResolver.currentPage = p
	for _, probe := range prev.probes {
		result, html := ldr.linkResolver.answer(probe)
		if result != probe.result || html != probe.html {
			return false
		}
	}

	p.HTML = prev.html
	p.FreeHTML = prev.freeHTML
	p.Warnings = append(p.Warnings, prev.warningsAdded...)
	return true
}

func (ldr *loader) generatePageHTML(p *model.NoteView) error {
	entry := ldr.built[p]
	if entry == nil || hasVolatileCharts(p) {
		return ldr.renderPageHTML(p)
	}

	if entry.render != nil && ldr.reuseRender(p, entry.render) {
		return nil
	}

	render := &renderedNote{resolvedLinks: p.ResolvedLinks}
	warningsBefore := len(p.Warnings)

	ldr.linkResolver.probes = &render.probes
	err := ldr.renderPageHTML(p)
	ldr.linkResolver.probes = nil
	if err != nil {
		return err
	}

	render.html = p.HTML
	render.freeHTML = p.FreeHTML
	render.warningsAdded = slices.Clone(p.Warnings[warningsBefore:])
	entry.render = render
	return nil
}

func (ldr *loader) renderPageHTML(p *model.NoteView) error {
	var buf bytes.Buffer

	ldr.linkResolver.currentPage = p

	err := ldr.md.Renderer().Render(&buf, p.Content, p.Ast())
	if err != nil {
		return fmt.Errorf("failed to render file: %w", err)
	}

	p.HTML = template.HTML(buf.String()) //nolint:gosec // it's safe from admins

	if p.HTML == "" && shouldWarnEmptyHTML(p.Ast()) {
		ldr.log.Warn("generated empty HTML", "path", p.Path, "content_len", len(p.Content))
	}

	// Generate free HTML if needed
	err = ldr.generateFreeHTML(p)
	if err != nil {
		ldr.log.Warn("failed to generate free HTML", "path", p.Path, "error", err)
		// Don't fail the whole process if free HTML generation fails
	}

	return nil
}

// buildBasenameIndex creates a map from lowercase basename to notes
// for O(1) lookup in extractInLinks instead of O(n) iteration per link.
// Also exposes it on NoteViews.BasenameMap for use by the template layer.
// Each candidate slice is sorted by (path depth asc, path asc) so wikilink
// resolution never depends on Go map iteration order.
func (ldr *loader) buildBasenameIndex() {
	ldr.nvs.BasenameMap = make(map[string][]*model.NoteView, len(ldr.nvs.PathMap))
	for path, note := range ldr.nvs.PathMap {
		filename := strings.TrimSuffix(filepath.Base(path), ".md")
		key := strings.ToLower(filename)
		ldr.nvs.BasenameMap[key] = append(ldr.nvs.BasenameMap[key], note)
	}
	for _, notes := range ldr.nvs.BasenameMap {
		sort.Slice(notes, func(i, j int) bool {
			di := strings.Count(notes[i].Path, "/")
			dj := strings.Count(notes[j].Path, "/")
			if di != dj {
				return di < dj
			}
			return notes[i].Path < notes[j].Path
		})
	}
}

func (ldr *loader) buildNameIndex() {
	ldr.nvs.NameMap = make(map[string][]*model.NoteView, len(ldr.nvs.PathMap))
	for _, note := range ldr.nvs.PathMap {
		seen := map[string]bool{}
		for _, name := range append([]string{note.Title}, note.Aliases...) {
			key := model.NormalizeName(name)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			ldr.nvs.NameMap[key] = append(ldr.nvs.NameMap[key], note)
		}
	}
	for _, notes := range ldr.nvs.NameMap {
		sort.Slice(notes, func(i, j int) bool { return notes[i].Path < notes[j].Path })
	}
}

func (ldr *loader) extractInLinks() {
	for _, p := range ldr.nvs.PathMap {
		if p.Ast() == nil {
			continue // raw file (e.g. .canvas, .base) — no AST to walk
		}
		for _, link := range ldr.wikilinks(p) {
			ldr.extractInLink(p, link)
		}
	}
}

// wikilinks returns the wikilinks of p's AST in document order.
func (ldr *loader) wikilinks(p *model.NoteView) []*wikilink.Node {
	if entry := ldr.built[p]; entry != nil {
		return entry.links
	}
	return collectWikilinks(p.Ast())
}

func collectWikilinks(doc ast.Node) []*wikilink.Node {
	var links []*wikilink.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if link, ok := n.(*wikilink.Node); ok && entering {
			links = append(links, link)
		}
		return ast.WalkContinue, nil
	})
	return links
}

func (ldr *loader) extractInLink(p *model.NoteView, link *wikilink.Node) {
	target := string(link.Target)

	// Strip trailing backslash from target: inside GFM table cells,
	// Obsidian escapes the pipe as \| so it's not treated as a column
	// separator. The goldmark wikilink parser splits on | but leaves
	// the backslash in the target (e.g. "page\" instead of "page").
	target = strings.TrimSuffix(target, `\`)

	// Skip image/video links - they should not be resolved as note links
	if resolveAsImage(link) {
		return
	}

	if fragment, found := resolveHeadingAnchor(ldr.nvs, p, link); !found {
		p.AddWarning(model.NoteWarningInfo, "broken link: %s#%s", target, fragment)
	}

	if target == "" && len(link.Fragment) > 0 {
		return
	}

	if pp := ldr.nvs.ResolveWikilinkTarget(p, target); pp != nil {
		// Use PermalinkOriginal for pages with custom slug (to avoid double encoding)
		// Use Permalink for regular pages (already transliterated)
		// Store in ResolvedLinks for rendering (do NOT mutate AST - breaks caching)
		if pp.Slug != "" {
			p.ResolvedLinks[target] = pp.PermalinkOriginal
		} else {
			p.ResolvedLinks[target] = pp.Permalink
		}
		pp.InLinks[p.Permalink] = struct{}{}

		return
	}

	if _, assetExists := p.AssetReplaces[target]; !assetExists {
		p.AddWarning(model.NoteWarningInfo, "broken link: %s", target)
	}
}

// parsedSource holds the intermediate result from parsing markdown source.
// Used between parseSource (AST extraction) and finishPage (patch application + rendering).
type parsedSource struct {
	src        SourceFile
	doc        ast.Node
	rawMeta    map[string]interface{}
	patchError string // set if vault patch compilation failed
}

// parseSource parses markdown into AST and extracts frontmatter.
// This is the first phase of note loading, before patches are applied.
func (ldr *loader) parseSource(src SourceFile) *parsedSource {
	var doc ast.Node
	var rawMeta map[string]interface{}

	if ldr.noteCache != nil {
		if cached := ldr.noteCache(src); cached != nil {
			doc = cached.Ast()
			// Use OriginalRawMeta (pre-patch) so patches can be re-applied cleanly.
			// Using RawMeta (post-patch) would cause patches to accumulate on
			// every reload (e.g. title suffix appended N times).
			rawMeta = cached.OriginalRawMeta
		}
	}

	if doc == nil {
		context := parser.NewContext()
		doc = ldr.md.Parser().Parse(text.NewReader(src.Content), parser.WithContext(context))
		rawMeta = meta.Get(context)
	}

	return &parsedSource{src: src, doc: doc, rawMeta: rawMeta}
}

// collectAndMergePatches gathers vault patches from sources with
// type: frontmatter-patch, merges them after the DB patches, and prepares the
// shared Jsonnet VM plus the patch-set hash used by the result cache.
func (ldr *loader) collectAndMergePatches(parsed []*parsedSource) {
	var vaultPatches []frontmatterpatch.CompiledPatch
	for _, ps := range parsed {
		typ, _ := ps.rawMeta["type"].(string)
		if typ != "frontmatter-patch" {
			continue
		}

		bodies, err := extractJsonnetBlocks(ps.doc, ps.src.Content)
		if err != nil {
			ps.patchError = err.Error()
			continue
		}

		patches, err := frontmatterpatch.CompileVaultPatches(
			ps.src.Path,
			toStringSlice(ps.rawMeta["include"]),
			toStringSlice(ps.rawMeta["exclude"]),
			bodies,
			toInt(ps.rawMeta["priority"]),
		)
		if err != nil {
			ps.patchError = err.Error()
			continue
		}

		vaultPatches = append(vaultPatches, patches...)
	}

	// Sort vault patches by priority, then description (path).
	sort.Slice(vaultPatches, func(i, j int) bool {
		if vaultPatches[i].Priority != vaultPatches[j].Priority {
			return vaultPatches[i].Priority < vaultPatches[j].Priority
		}
		return vaultPatches[i].Description < vaultPatches[j].Description
	})

	// Merge: DB patches first, then vault patches.
	ldr.frontmatterPatches = append(ldr.frontmatterPatches, vaultPatches...)
	if len(ldr.frontmatterPatches) > 0 {
		ldr.jsonnetVM = frontmatterpatch.NewVM()
		// Hash the full merged set (DB + vault) once. Any patch change — admin or
		// note-defined — flips this and invalidates the whole result cache.
		ldr.patchSetHash = frontmatterpatch.PatchSetHash(ldr.frontmatterPatches)
	}
}

// finishPage applies frontmatter patches, extracts metadata, and prepares
// the NoteView for rendering. This is the second phase of note loading.
func (ldr *loader) finishPage(ps *parsedSource) (*model.NoteView, error) {
	pp := model.NoteView{
		Path:      ps.src.Path,
		PathID:    ps.src.PathID,
		Content:   ps.src.Content,
		InLinks:   make(map[string]struct{}),
		Subgraphs: make(map[string]*model.NoteSubgraph),
		Assets:    make(map[string]struct{}),

		PartialRenderer: &PartialRenderer{md: ldr.md, resolver: ldr.linkResolver},

		ResolvedLinks: make(map[string]string),

		AssetReplaces: ps.src.Assets,
	}

	for k, v := range ps.src.Assets {
		if v == nil {
			pp.AddWarning(model.NoteWarningInfo, "asset %s is missing in the storage", k)
		}
	}

	// Snapshot pre-patch rawMeta so future cached reloads can start from the
	// original values rather than the already-patched ones.  We must make a
	// shallow copy because ApplyPatches mutates the map in-place; without a copy,
	// OriginalRawMeta would point to the same map and end up patched too.
	rawMeta := ps.rawMeta
	origRawMeta := make(map[string]interface{}, len(rawMeta))
	for k, v := range rawMeta {
		origRawMeta[k] = v
	}
	pp.OriginalRawMeta = origRawMeta

	// Apply frontmatter patches.
	var appliedPatches []model.AppliedFrontmatterPatch
	rawMeta, appliedPatches = ldr.applyFrontmatterPatches(ps.src.Path, rawMeta, &pp)

	pp.RawMeta = rawMeta
	pp.AppliedFrontmatterPatches = appliedPatches

	// Extract slug from metadata before preparing permalink
	if slugI, ok := pp.RawMeta["slug"]; ok {
		if slugStr, isString := slugI.(string); isString {
			pp.Slug = slugStr
		}
	}

	pp.PreparePermalink(ldr.config.URLNormalizationMethod)
	pp.SetAst(ps.doc)

	// Set content and page for partial renderer.
	if partialRenderer, ok := pp.PartialRenderer.(*PartialRenderer); ok {
		partialRenderer.SetContent(ps.doc, ps.src.Content)
		partialRenderer.SetPage(&pp)
	}

	pp.Title = pp.ExtractTitle()
	pp.Free = pp.RawMeta["free"] == true

	err := pp.ExtractSubgraphs()
	if err != nil {
		return nil, fmt.Errorf("failed to extract subgraphs: %w", err)
	}

	err = pp.ExtractMetaData()
	if err != nil {
		return nil, fmt.Errorf("failed to extract metadata: %w", err)
	}

	return &pp, nil
}

func (ldr *loader) applyFrontmatterPatches(
	path string,
	rawMeta map[string]interface{},
	pp *model.NoteView,
) (map[string]interface{}, []model.AppliedFrontmatterPatch) {
	if len(ldr.frontmatterPatches) == 0 {
		return rawMeta, nil
	}

	var result frontmatterpatch.ApplyResult
	if ldr.patchCache != nil {
		// Cache hit returns a private deep copy; cache miss applies patches and
		// stores a snapshot. Either way the result is byte-identical to the
		// direct ApplyPatches below.
		result = ldr.patchCache.CachedApply(
			ldr.jsonnetVM, ldr.frontmatterPatches, ldr.patchSetHash, path, rawMeta)
	} else {
		result = frontmatterpatch.ApplyPatches(ldr.jsonnetVM, ldr.frontmatterPatches, path, rawMeta)
	}

	// Convert AppliedPatch to model.AppliedFrontmatterPatch.
	applied := make([]model.AppliedFrontmatterPatch, len(result.AppliedPatches))
	for i, p := range result.AppliedPatches {
		applied[i] = model.AppliedFrontmatterPatch{
			PatchID:     p.PatchID,
			Description: p.Description,
		}
	}

	// Add warnings to the note.
	for _, warning := range result.Warnings {
		pp.AddWarning(model.NoteWarningWarning, "frontmatter patch: %s", warning)
	}

	return result.RawMeta, applied
}

func (ldr *loader) resolveLangRedirects() {
	// Iterate in sorted path order so lang groups (and their symmetric-pair
	// wiring) are built deterministically, independent of Go map order.
	paths := make([]string, 0, len(ldr.nvs.PathMap))
	for path := range ldr.nvs.PathMap {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	for _, path := range paths {
		p := ldr.nvs.PathMap[path]
		if len(p.LangRedirectTargets) == 0 {
			continue
		}

		seen := make(map[string]struct{})

		for _, target := range p.LangRedirectTargets {
			resolved := ldr.nvs.ResolveLangRedirectTarget(p, target)
			if resolved == nil {
				p.AddWarning(model.NoteWarningWarning,
					"lang_redirect target not found: %s", target)
				continue
			}
			if resolved == p {
				p.AddWarning(model.NoteWarningWarning,
					"lang_redirect target %s resolves to the note itself", target)
				continue
			}
			if resolved.Lang == "" {
				p.AddWarning(model.NoteWarningWarning,
					"lang_redirect target %s has no lang field", target)
				continue
			}
			if _, dup := seen[resolved.Lang]; dup {
				p.AddWarning(model.NoteWarningWarning,
					"lang_redirect duplicate language: %s", resolved.Lang)
				continue
			}
			seen[resolved.Lang] = struct{}{}

			p.LangRedirects = append(p.LangRedirects, model.LangRedirect{
				Lang: resolved.Lang,
				Note: resolved,
				URL:  resolved.Permalink,
			})
		}

		if len(p.LangRedirects) > 0 {
			ldr.buildLangGroup(p)
		}
	}
}

// langGroupContains reports whether `n` is part of `g` (as hub or version).
func langGroupContains(g *model.LangGroup, n *model.NoteView) bool {
	if g == nil {
		return false
	}
	if g.Hub == n {
		return true
	}
	for _, v := range g.Versions {
		if v.Note == n {
			return true
		}
	}
	return false
}

// buildLangGroup creates a LangGroup for a hub page and populates
// LangAlternatives on both the hub and each target note.
func (ldr *loader) buildLangGroup(hub *model.NoteView) {
	group := &model.LangGroup{
		Hub:      hub,
		Versions: hub.LangRedirects,
	}

	hub.LangGroup = group

	allAlts := make(map[string]*model.NoteView, len(hub.LangRedirects)+1)
	for _, lr := range hub.LangRedirects {
		allAlts[lr.Lang] = lr.Note
	}
	if hub.Lang != "" {
		allAlts[hub.Lang] = hub
	}

	hub.LangAlternatives = make(map[string]*model.NoteView, len(allAlts))
	for lang, note := range allAlts {
		if note != hub {
			hub.LangAlternatives[lang] = note
		}
	}

	for _, lr := range hub.LangRedirects {
		if lr.Note.LangGroup != nil {
			// If the existing group already lists `hub` (symmetric pair
			// A↔B), the earlier pass wired up LangAlternatives correctly —
			// silently skip. Only warn when an unrelated note has claimed
			// the target, which is a real misconfiguration (A→C and B→C).
			if !langGroupContains(lr.Note.LangGroup, hub) {
				hub.AddWarning(model.NoteWarningWarning,
					"lang_redirect target %s already belongs to another lang group, skipping", lr.Note.Path)
			}
			continue
		}
		lr.Note.LangGroup = group
		lr.Note.LangAlternatives = make(map[string]*model.NoteView, len(allAlts))
		for lang, note := range allAlts {
			if note != lr.Note {
				lr.Note.LangAlternatives[lang] = note
			}
		}
	}
}
