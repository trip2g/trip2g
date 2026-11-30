package noteloader

import (
	"bytes"
	"context"
	"fmt"
	htmltemplate "html/template"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"trip2g/internal/db"
	"trip2g/internal/frontmatterpatch"
	"trip2g/internal/layoutloader"
	"trip2g/internal/logger"
	"trip2g/internal/mdloader"
	"trip2g/internal/model"
	"trip2g/internal/pagecache"
	"trip2g/internal/sitemap"
	"trip2g/internal/templateviews"

	"github.com/blevesearch/bleve/v2"
)

type RawNote struct {
	Path      string
	PathID    int64
	VersionID int64
	Content   string
	CreatedAt time.Time
	Embedding []byte // raw embedding bytes, converted to []float32 later
}

// RawNoteChunk is a chunk row as returned by the DB query (Embedding as raw bytes).
type RawNoteChunk struct {
	VersionID   int64
	ChunkIndex  int64
	ModelID     *int64
	ContentHash []byte
	Content     string
	Embedding   []byte
	Path        string
}

// RawNoteChunkKey is a chunk row without its text and vector, enough to tell
// whether the chunk changed since it was read.
type RawNoteChunkKey struct {
	VersionID   int64
	ChunkIndex  int64
	ModelID     *int64
	ContentHash []byte
	Path        string
}

// RawNoteEmbedding is a whole-note embedding row (Embedding as raw bytes).
type RawNoteEmbedding struct {
	VersionID int64
	Embedding []byte
}

type RawAsset struct {
	VersionID int64
	Path      string
	NoteAsset db.NoteAsset

	AbsolutePath string
}

type Env interface {
	RawNotes(ctx context.Context) ([]RawNote, error)
	RawAssets(ctx context.Context) ([]RawAsset, error)
	RawNoteChunkKeys(ctx context.Context) ([]RawNoteChunkKey, error)
	RawNoteChunksByVersionIDs(ctx context.Context, versionIDs []int64) ([]RawNoteChunk, error)
	RawNoteEmbeddings(ctx context.Context) ([]RawNoteEmbedding, error)
	NoteAssetExists(ctx context.Context, asset db.NoteAsset) (bool, error)
	NoteAssetPath(asset db.NoteAsset) string
	PublicURL() string
	Logger() logger.Logger

	// IsDevMode reports whether this is a development instance. It drives
	// jet.DevelopmentMode for layout templates: false (production) caches the
	// compiled layout per reload, true re-parses every render for live reload.
	IsDevMode() bool

	// LoadFrontmatterPatches loads and compiles frontmatter patches from database
	LoadFrontmatterPatches(ctx context.Context) ([]frontmatterpatch.CompiledPatch, error)

	// LoadSiteConfig loads site-wide configuration from database (hot-reloadable)
	LoadSiteConfig(ctx context.Context) (model.SiteConfig, error)

	ListAllSubgraphs(ctx context.Context) ([]db.Subgraph, error)

	layoutloader.Env
}

type Loader struct {
	sync.Mutex

	// loadMu serialises Load, which builds the next snapshot and the search
	// index state outside the embedded lock. Each Load reads the database only
	// once it holds loadMu, so the last one to publish has read the latest data.
	loadMu sync.Mutex

	env Env
	nvs *model.NoteViews
	log logger.Logger

	// generation counts successful Load calls, bumped atomically with the nvs
	// swap below. Consumers that cache derived state (e.g. the asset-publicness
	// index) compare it against a locally-stored value to detect a reload
	// without needing an explicit invalidation call — closing the TOCTOU window
	// where a new snapshot is published but stale derived state is still served.
	generation uint64

	layouts *model.Layouts

	searchIndex       bleve.Index
	contentHashes     map[int64][32]byte    // PathID -> content hash for incremental indexing
	indexedPermalinks map[int64]string      // PathID -> permalink of docs currently in the index
	searchTexts       map[string]searchText // permalink -> text the document was indexed with

	// searchIndexPath, when set, puts the bleve index on disk under this
	// directory instead of holding it in the heap. See SetSearchIndexPath.
	searchIndexPath string

	// adoptOnNextBuild marks an index that was opened from disk rather than
	// built here, so the next build reconciles it against the database before
	// walking the notes. See adoptPersistedIndex.
	adoptOnNextBuild bool

	chunks []model.NoteChunk // per-chunk embeddings for vector search

	// chunkVersions is what the last chunk read holds per note version, so the
	// next one reads only versions that are new or changed. chunkPool shares
	// them with other loaders; see SetChunkPool.
	chunkVersions map[int64]*versionChunks
	chunkPool     *ChunkPool

	// prevHTML holds the rendered HTML of notes from the previous Load cycle,
	// captured just before re-rendering changed notes. Replaced entirely each Load.
	// Used by the changedBlocks GraphQL resolver to diff old vs new HTML.
	prevHTML map[int64]htmltemplate.HTML

	// requireSignin holds the sign-in subgraph names the last Load rendered with.
	requireSignin map[string]bool

	version            string
	config             mdloader.Config
	frontmatterPatches []frontmatterpatch.CompiledPatch
	chartData          mdloader.ChartDataProvider

	// patchCache persists frontmatter-patch results across reloads, alongside the
	// note (AST) cache held in l.nvs. It skips re-running the Jsonnet VM per note
	// when neither the note's frontmatter nor the patch set changed.
	patchCache *frontmatterpatch.ResultCache

	// buildCache reuses the metadata and HTML of notes a reload did not reach.
	buildCache *mdloader.BuildCache

	// validate is set by EnableValidation. validateCache exists only then.
	validate      bool
	validateCache *mdloader.ValidateCache
}

func New(version string, env Env, config mdloader.Config) *Loader {
	return &Loader{
		env: env,
		log: logger.WithPrefix(env.Logger(), version+" noteloader:"),

		version:    version,
		config:     config,
		patchCache: frontmatterpatch.NewResultCache(),
		buildCache: mdloader.NewBuildCache(),
		chunkPool:  NewChunkPool(),

		nvs:     model.NewNoteViews(),
		layouts: &model.Layouts{},
	}
}

// EnableValidation makes Load run the validators notes list in "validate".
// Only a loader whose warnings are read needs it; elsewhere it is wasted time,
// and a loader holding part of the vault reports validators it can't see as
// missing.
func (l *Loader) EnableValidation() {
	l.Lock()
	defer l.Unlock()
	l.validate = true
	l.validateCache = mdloader.NewValidateCache()
}

// Close releases the search index. It matters only for an on-disk index: the
// directory is locked while open, so a second loader (or a restarted process
// that raced the old one) cannot use it until this returns. An in-memory index
// has nothing to release.
//
// A crash without Close is survivable — scorch replays what it persisted, and a
// note indexed but not yet flushed is re-indexed on the next load because its
// hash will not match — but a clean close reopens several times faster.
func (l *Loader) Close() error {
	l.Lock()
	defer l.Unlock()

	if l.searchIndex == nil {
		return nil
	}
	index := l.searchIndex
	l.searchIndex = nil
	if err := index.Close(); err != nil {
		return fmt.Errorf("failed to close search index: %w", err)
	}
	return nil
}

// SetSearchIndexPath moves the full-text index out of the heap and onto disk
// under path. Empty (the default) keeps the historical in-memory index.
//
// The index is stored under <path>/<version>/<schema>, so the "live" and
// "latest" loaders never share one. Call it before the first Load.
//
// Why it exists: the in-memory index is upsidedown over gtreap, and it costs
// roughly 35x the size of the indexed text — measured 350 MB of heap for 10 MB
// of notes. On disk the same corpus costs 4 MB of heap, and a restart reopens
// it in milliseconds instead of spending seconds rebuilding it.
func (l *Loader) SetSearchIndexPath(path string) {
	l.Lock()
	defer l.Unlock()
	l.searchIndexPath = path
}

// SetChunkPool makes the loader share note chunks and their vectors with the
// other loaders of pool. Call it before the first Load.
func (l *Loader) SetChunkPool(pool *ChunkPool) {
	l.Lock()
	defer l.Unlock()
	l.chunkPool = pool
}

// SetFrontmatterPatches sets the frontmatter patches to apply during note loading.
func (l *Loader) SetFrontmatterPatches(patches []frontmatterpatch.CompiledPatch) {
	l.Lock()
	defer l.Unlock()
	l.frontmatterPatches = patches
}

// SetChartDataProvider wires the cached-data provider for url/internal datachart
// sources. Safe to leave unset — those charts then render a loader.
func (l *Loader) SetChartDataProvider(p mdloader.ChartDataProvider) {
	l.Lock()
	defer l.Unlock()
	l.chartData = p
}

type LoadOptions struct {
	SkipSearchIndex bool
}

//nolint:gocognit,funlen // complex loading logic with multiple data sources
func (l *Loader) Load(ctx context.Context, options LoadOptions) error {
	l.loadMu.Lock()
	defer l.loadMu.Unlock()

	// Load site config from database (hot-reloadable URL normalization method, etc.)
	siteConfig, err := l.env.LoadSiteConfig(ctx)
	if err != nil {
		return fmt.Errorf("failed to load site config: %w", err)
	}
	if siteConfig.URLNormalizationMethod.Valid() {
		l.config.URLNormalizationMethod = siteConfig.URLNormalizationMethod
	}
	if siteConfig.WikilinkResolution.Valid() {
		l.config.WikilinkResolution = siteConfig.WikilinkResolution
	}

	// Load frontmatter patches from database before loading notes
	patches, err := l.env.LoadFrontmatterPatches(ctx)
	if err != nil {
		return fmt.Errorf("failed to load frontmatter patches: %w", err)
	}
	// Bypass note cache if patches changed so cached notes get re-parsed with new patches applied.
	patchesChanged := patchListChanged(l.frontmatterPatches, patches)
	l.frontmatterPatches = patches

	notes, err := l.env.RawNotes(ctx)
	if err != nil {
		return fmt.Errorf("failed to get notes: %w", err)
	}

	assets, err := l.env.RawAssets(ctx)
	if err != nil {
		return fmt.Errorf("failed to get note assets: %w", err)
	}

	assetMap := buildAssetMap(assets)

	// Every database read happens before mdloader.Load: parsing, validating
	// and rendering a large vault can use up ctx's deadline.
	dbSubgraphs, err := l.env.ListAllSubgraphs(ctx)
	if err != nil {
		return fmt.Errorf("failed to list subgraphs: %w", err)
	}

	requireSignin := make(map[string]bool, len(dbSubgraphs))
	for _, sg := range dbSubgraphs {
		if sg.RequireSignin {
			requireSignin[sg.Name] = true
		}
	}

	// A cached note's HTML embeds other notes by the sign-in flags of the load
	// that rendered it, so a flag change re-renders every note.
	if !maps.Equal(l.requireSignin, requireSignin) {
		patchesChanged = true
	}
	l.requireSignin = requireSignin

	chunks, err := l.refreshChunks(ctx)
	if err != nil {
		// Non-fatal: chunks may not exist yet (before first chunk embedding run)
		l.log.Warn("failed to load note chunks", "err", err)
		chunks = nil
	}

	mdSources := []mdloader.SourceFile{}
	templateSources := []model.LayoutSourceFile{}
	embeddingMap := make(map[int64][]byte) // version_id -> raw embedding bytes

	const layoutBasePath = "_layouts"

	for _, note := range notes {
		ext := filepath.Ext(note.Path)

		if ext == ".json" && strings.HasSuffix(note.Path, ".html.json") {
			ext = ".html.json"
		}

		switch ext {
		case ".md", ".canvas", ".base", ".excalidraw":
			// .canvas (JSON) and .base (YAML) are forwarded to mdloader as
			// SourceFiles; mdloader's isRawFile branch stores them verbatim
			// without markdown parsing. Without this case they'd hit the
			// "unknown note extension" default and never reach NoteViews.
			mdSources = append(mdSources, mdloader.SourceFile{
				Path:      note.Path,
				PathID:    note.PathID,
				VersionID: note.VersionID,
				Content:   l.contentBytes(note),
				Assets:    assetMap[note.VersionID],
				CreatedAt: note.CreatedAt,
			})

			if ext == ".md" && len(note.Embedding) > 0 {
				embeddingMap[note.VersionID] = note.Embedding
			}

		case ".html", ".html.json":
			path := strings.Trim(note.Path, "/")

			// handle layouts only under _layouts/
			if !strings.HasPrefix(path, layoutBasePath) {
				continue
			}

			templateSources = append(templateSources, model.LayoutSourceFile{
				Path:            note.Path,
				VersionID:       note.VersionID,
				ID:              path[len(layoutBasePath) : len(path)-len(ext)],
				Content:         note.Content,
				OriginalContent: note.Content,
				Assets:          assetMap[note.VersionID],
			})

		default:
			l.log.Warn("unknown note extension", "path", note.Path, "ext", ext)
		}
	}

	// Capture HTML of notes that are about to be re-rendered.
	// Used by changedBlocks resolver to diff old vs new HTML.
	// NOTE: when patchesChanged==true, NoteCache returns nil for all notes immediately
	// so prevLocalHTML won't be populated even for content-changed notes — acceptable edge case.
	var prevMu sync.Mutex
	prevLocalHTML := make(map[int64]htmltemplate.HTML)

	mdOptions := mdloader.Options{
		Sources:   mdSources,
		Log:       logger.WithPrefix(l.log, "mdloader:"),
		Version:   l.version,
		Config:    l.config,
		PublicURL: l.env.PublicURL(),
		// NoteCache returns cached NoteView if content matches to skip parsing.
		// NOTE: If AutoLowerWikilinks is enabled, old.Content is normalized but
		// source.Content is not, causing cache misses. This is acceptable since
		// AutoLowerWikilinks is deprecated and will be removed.
		// Bypass cache when patches changed: cached notes must be re-parsed so
		// new/updated patches are applied (routes, etc. derived from patches would
		// otherwise remain stale for content-unchanged notes).
		NoteCache: func(source mdloader.SourceFile) *model.NoteView {
			if patchesChanged {
				return nil
			}
			old, ok := l.nvs.PathMap[source.Path]
			if !ok {
				return nil
			}
			if bytes.Equal(old.Content, source.Content) {
				return old
			}
			// Content changed: save old HTML before re-render for diff.
			// NoteCache may be called concurrently by mdloader workers.
			prevMu.Lock()
			prevLocalHTML[old.PathID] = old.HTML
			prevMu.Unlock()
			return nil
		},
		FrontmatterPatches: l.frontmatterPatches,
		ChartData:          l.chartData,
		PatchCache:         l.patchCache,
		BuildCache:         l.buildCache,
		Validate:           l.validate,
		ValidateCache:      l.validateCache,

		RequireSigninSubgraphs: requireSignin,
	}

	nvs, err := mdloader.Load(mdOptions)
	if err != nil {
		return fmt.Errorf("failed to load pages: %w", err)
	}

	var requireSigninNames []string
	for name, noteSg := range nvs.Subgraphs {
		if noteSg.RequireSignin {
			requireSigninNames = append(requireSigninNames, name)
		}
	}
	l.log.Info("subgraphs enriched", "total", len(nvs.Subgraphs), "require_signin", requireSigninNames)
	l.log.Debug("load layouts")

	layoutOptions := layoutloader.Options{
		BasePath: layoutBasePath,
	}

	layouts, err := layoutloader.Load(l.env, templateSources, layoutOptions)
	if err != nil {
		return fmt.Errorf("failed to load layouts: %w", err)
	}

	smokeRenderLayouts(layouts, nvs, l.log)

	var searchIndex bleve.Index

	if !options.SkipSearchIndex {
		l.log.Debug("build search index")

		searchIndex, err = l.buildSearchIndex(nvs)
		if err != nil {
			return fmt.Errorf("failed to build search index: %w", err)
		}
	}

	l.assignEmbeddings(nvs, embeddingMap)

	err = l.generateSitemap(nvs)
	if err != nil {
		return err
	}

	nvs.RSSFeeds = templateviews.FindRSSFeeds(nvs)

	l.log.Debug("done")

	l.Lock()
	l.generation++
	nvs.Generation = l.generation
	l.nvs = nvs
	// Only replace prevHTML when this Load cycle actually re-rendered notes.
	// Spurious reloads (e.g. triggered by subgraph/webhook handling after a save)
	// have count=0 and must not clear the prevHTML that the changedHtmlSelectors
	// resolver is about to read.
	if len(prevLocalHTML) > 0 {
		l.prevHTML = prevLocalHTML
	}
	if !options.SkipSearchIndex {
		l.searchIndex = searchIndex
	}
	l.layouts = layouts
	l.chunks = chunks
	l.Unlock()

	return nil
}

// contentBytes returns note's content, sharing the bytes of the previous
// snapshot when they are the same instead of copying every note on each load.
func (l *Loader) contentBytes(note RawNote) []byte {
	old, ok := l.nvs.PathMap[note.Path]
	if ok && string(old.Content) == note.Content {
		return old.Content
	}
	return []byte(note.Content)
}

// buildAssetMap maps version_id -> note-relative asset path -> replace info.
// Asset URLs are stable, content-addressed paths served by trip2g itself
// (/_system/assets/{sha256}/{fileName}) — no storage round-trip, no expiry.
func buildAssetMap(assets []RawAsset) map[int64]map[string]*model.NoteAssetReplace {
	assetMap := make(map[int64]map[string]*model.NoteAssetReplace)

	for _, asset := range assets {
		noteMap, ok := assetMap[asset.VersionID]
		if !ok {
			noteMap = make(map[string]*model.NoteAssetReplace)
			assetMap[asset.VersionID] = noteMap
		}

		noteMap[asset.Path] = &model.NoteAssetReplace{
			ID:           asset.NoteAsset.ID,
			URL:          model.NoteAssetURLPath(asset.NoteAsset.Sha256Hash, asset.NoteAsset.FileName),
			Hash:         asset.NoteAsset.Sha256Hash,
			FileName:     asset.NoteAsset.FileName,
			AbsolutePath: asset.AbsolutePath,
			Size:         asset.NoteAsset.Size,
		}
	}

	return assetMap
}

func (l *Loader) NoteViews() *model.NoteViews {
	l.Lock()
	defer l.Unlock()
	return l.nvs.Copy() // TODO: optimize
}

// Generation returns the number of successful Load calls so far. It changes
// atomically with the published snapshot (same lock), so comparing it across
// calls detects a reload without an explicit invalidation signal.
func (l *Loader) Generation() uint64 {
	l.Lock()
	defer l.Unlock()
	return l.generation
}

// PreviousHTML returns the rendered HTML of a note from the previous Load cycle,
// captured just before re-rendering. Returns false if the note was not re-rendered
// in the last Load (new note, unchanged note, or patchesChanged cycle).
func (l *Loader) PreviousHTML(pathID int64) (htmltemplate.HTML, bool) {
	l.Lock()
	defer l.Unlock()
	h, ok := l.prevHTML[pathID]
	return h, ok
}

func (l *Loader) Layouts() *model.Layouts {
	l.Lock()
	defer l.Unlock()
	return l.layouts
}

func (l *Loader) NoteByPath(path string) *model.NoteView {
	l.Lock()
	defer l.Unlock()

	return l.nvs.Map[path]
}

func (l *Loader) assignEmbeddings(nvs *model.NoteViews, embeddingMap map[int64][]byte) {
	count := 0
	for _, nv := range nvs.List {
		if rawEmb, ok := embeddingMap[nv.VersionID]; ok {
			nv.Embedding = model.BytesToFloat32Slice(rawEmb)
			count++
		}
	}

	l.log.Debug("embeddings loaded", "count", count, "total_notes", len(nvs.List))
}

func (l *Loader) generateSitemap(nvs *model.NoteViews) error {
	sitemapBytes, err := sitemap.Generate(nvs, l.env.PublicURL())
	if err != nil {
		return fmt.Errorf("failed to generate sitemap: %w", err)
	}

	nvs.Sitemap = sitemapBytes

	nvs.SitemapGzip, err = pagecache.Gzip(sitemapBytes)
	if err != nil {
		return fmt.Errorf("failed to gzip sitemap: %w", err)
	}

	// Generate per-domain sitemaps.
	scheme := "https"
	if strings.HasPrefix(l.env.PublicURL(), "http://") {
		scheme = "http"
	}
	for _, domain := range nvs.CustomDomains() {
		domainURL := scheme + "://" + domain
		domainSitemap, domainErr := sitemap.GenerateForDomain(nvs, domain, domainURL)
		if domainErr != nil {
			l.log.Warn("failed to generate domain sitemap", "domain", domain, "err", domainErr)
			continue
		}
		if len(domainSitemap) == 0 {
			continue
		}
		domainSitemapGzip, gzipErr := pagecache.Gzip(domainSitemap)
		if gzipErr != nil {
			l.log.Warn("failed to gzip domain sitemap", "domain", domain, "err", gzipErr)
			continue
		}
		nvs.DomainSitemaps[domain] = domainSitemap
		nvs.DomainSitemapsGzip[domain] = domainSitemapGzip
	}

	return nil
}

// NoteChunks returns the in-memory chunk list for vector search.
func (l *Loader) NoteChunks() []model.NoteChunk {
	l.Lock()
	defer l.Unlock()
	return l.chunks
}

// ReloadEmbeddings re-reads the whole-note embeddings, and the chunks that
// changed, from the DB into the published snapshot without re-rendering any
// note. The embedding
// job writes both after the notes were loaded, so this is what makes them
// reach vector search and similar-notes before the next full Load.
func (l *Loader) ReloadEmbeddings(ctx context.Context) error {
	// Load writes embeddings onto the same cached note views.
	l.loadMu.Lock()
	defer l.loadMu.Unlock()

	embeddings, err := l.env.RawNoteEmbeddings(ctx)
	if err != nil {
		return fmt.Errorf("failed to get note embeddings: %w", err)
	}

	embeddingMap := make(map[int64][]byte, len(embeddings))
	for _, e := range embeddings {
		if len(e.Embedding) > 0 {
			embeddingMap[e.VersionID] = e.Embedding
		}
	}

	chunks, err := l.refreshChunks(ctx)
	if err != nil {
		return fmt.Errorf("failed to load note chunks: %w", err)
	}

	l.Lock()
	defer l.Unlock()
	l.assignEmbeddings(l.nvs, embeddingMap)
	l.chunks = chunks

	return nil
}

// patchListChanged reports whether the new patch list differs from the old one
// by comparing lengths, IDs, and compiled source of each patch.
func patchListChanged(old, newPatches []frontmatterpatch.CompiledPatch) bool {
	if len(old) != len(newPatches) {
		return true
	}
	for i := range old {
		if old[i].ID != newPatches[i].ID || old[i].WrappedSource != newPatches[i].WrappedSource {
			return true
		}
	}
	return false
}
