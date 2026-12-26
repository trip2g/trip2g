package model

import (
	"fmt"
	"html/template"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"trip2g/internal/obsidiancanvas"
	rl2 "trip2g/internal/russkayalatinica2"
	"unicode"

	"github.com/yuin/goldmark/ast"
	"golang.org/x/text/unicode/norm"
)

// TOC display constants.
const (
	TOCDisplayAuto = iota
	TOCDisplayShow
	TOCDisplayHide
)

type NoteViewHeading struct {
	Text  string
	Level int
	ID    string
}

type NoteViewHeadings []NoteViewHeading

type NoteWarningLevel int

const (
	NoteWarningInfo NoteWarningLevel = iota
	NoteWarningWarning
	NoteWarningCritical
)

// ValidatorUnresolved is the NoteWarning.Validator of a validate-pass message
// that names no validator note: a broken "validate" value, an unresolved target
// or a note whose frontmatter can't be encoded for the validators.
const ValidatorUnresolved = "<unresolved>"

type NoteWarning struct {
	Level   NoteWarningLevel
	Message string

	// Validator is the path of the validator note that produced the warning,
	// ValidatorUnresolved for other validate-pass problems, empty for any
	// warning that doesn't come from the validate pass.
	Validator string
}

func (l NoteWarningLevel) String() string {
	switch l {
	case NoteWarningInfo:
		return "info"
	case NoteWarningWarning:
		return "warning"
	case NoteWarningCritical:
		return "critical"
	}
	return "unknown"
}

type NoteAssetReplace struct {
	ID   int64
	URL  string
	Hash string

	// FileName is the served file name (last URL path segment). Combined with
	// Hash it identifies the exact asset row: two note_assets rows can share a
	// Hash (identical bytes) under different FileNames, and publicness/access
	// must be decided per (Hash, FileName), never per Hash alone — see
	// internal/assetindex.
	FileName string

	AbsolutePath string

	Size int64
}

type NoteViewSection struct {
	// ID is the heading's anchor: the id the page HTML and TOC() use.
	ID          string
	Level       int
	Title       string
	TitleHTML   SafeHTML
	ContentHTML SafeHTML

	// SectionsFunc is set by PartialRenderer to enable nested section extraction.
	SectionsFunc func(level int) []NoteViewSection `json:"-"`
	// SectionFunc is set by PartialRenderer to enable finding a section by title.
	SectionFunc func(title string) *NoteViewSection `json:"-"`
}

// Sections returns subsections at the specified heading level.
// This allows nested iteration over sections in templates.
func (s *NoteViewSection) Sections(level int) []NoteViewSection {
	if s.SectionsFunc == nil {
		return nil
	}
	return s.SectionsFunc(level)
}

// Section finds a subsection by its heading title.
// Returns an untyped nil if no heading with the given title is found,
// so templates can compare the result with nil.
func (s *NoteViewSection) Section(title string) any {
	if s.SectionFunc == nil {
		return nil
	}
	section := s.SectionFunc(title)
	if section == nil {
		return nil
	}
	return section
}

// NoteViewHeadingBlock is an alias for NoteViewSection (deprecated, use NoteViewSection).
type NoteViewHeadingBlock = NoteViewSection

// NoteViewListItem represents a single item in a markdown list. Text is the
// item's own content as plain text, HTML the same content rendered the way
// the page renders it, without the <li> and without nested lists.
type NoteViewListItem struct {
	Text string
	HTML SafeHTML
	URL  string
	// Task is "" for a plain item, "todo" for "[ ]" and "done" for any other
	// mark: Obsidian renders every non-space mark as a checked box.
	Task string
	// TaskMark is the raw character between the brackets ("x", "/", "-", ...),
	// " " for an open task and "" for a plain item.
	TaskMark string
	Children []NoteViewListItem
}

// NoteViewImage is an image of the note: a markdown image or an Obsidian
// embed, with the URL resolved the same way the page renders it.
type NoteViewImage struct {
	URL   string
	Alt   string
	Title string
}

// NoteViewCodeBlock is a fenced code block. Lang is the first word of the
// info string, Info the whole string, Content the raw text and HTML the block
// as the page renders it.
type NoteViewCodeBlock struct {
	Lang    string
	Info    string
	Content string
	HTML    SafeHTML
}

// NoteViewList represents a top-level markdown list with recursive items.
type NoteViewList struct {
	Items    []NoteViewListItem
	MaxDepth int
}

type NoteViewPartialRenderer interface {
	Sections(level int) []NoteViewSection
	// Section returns a *NoteViewSection, or an untyped nil if none matches.
	Section(title string) any
	Introduce() NoteViewSection
	// IntroText returns the first non-empty paragraph of the intro as plain text.
	IntroText() string

	// HeadingBlocks is deprecated, use Sections instead.
	HeadingBlocks(level int) []NoteViewSection

	// FirstList returns the first top-level *NoteViewList, or an untyped nil if none found.
	FirstList() any
	// Lists returns all top-level lists.
	Lists() []NoteViewList
	// FirstImageURL returns the URL of the first image (top-level ast.Image or first paragraph).
	FirstImageURL() string
	// Images returns every image of the note in document order.
	Images() []NoteViewImage
	// CodeBlocks returns the fenced code blocks whose Lang equals lang, or all of them for "".
	CodeBlocks(lang string) []NoteViewCodeBlock
}

// SearchMatchOrigin indicates how a search result was found.
type SearchMatchOrigin string

const (
	SearchMatchText   SearchMatchOrigin = "TEXT"
	SearchMatchVector SearchMatchOrigin = "VECTOR"
	SearchMatchHybrid SearchMatchOrigin = "HYBRID"
)

type SearchResult struct {
	TitleSegments   []HighlightSegment
	ContentSegments []HighlightSegment
	MatchedTerms    []string // surface forms of the matched words, for highlighting a page
	URL             string
	Score           float64           // Combined score for ranking (higher is better)
	MatchOrigin     SearchMatchOrigin // How this result was found
	ChunkIndex      *int              // Optional chunk index for focused retrieval

	NoteView *NoteView
}

type AppliedFrontmatterPatch struct {
	PatchID     int
	Description string
}

// LangRedirect represents a resolved language alternative for a note.
type LangRedirect struct {
	Lang string    // language code from the target note's lang field (e.g., "en", "ru")
	Note *NoteView `json:"-"` // resolved target note (populated post-load)
	URL  string    // resolved permalink path for the target note (full URL built at render time)
}

// LangGroup links a hub page with all its language versions.
// Shared by the hub and every target page so each can discover siblings.
type LangGroup struct {
	Hub      *NoteView      `json:"-"` // the page that declared lang_redirect
	Versions []LangRedirect // all resolved language versions (same slice as Hub.LangRedirects)
}

type NoteView struct {
	Path  string
	Title string
	HasH1 bool // true if note content starts with an H1 heading (used as title)

	PathID           int64
	VersionID        int64
	VersionCreatedAt time.Time `json:"-"`
	CreatedAt        time.Time

	Content []byte
	HTML    template.HTML
	ast     ast.Node // hide from JSON

	PartialRenderer NoteViewPartialRenderer

	// If the field `free_paragraphs` is present, then thin field will
	// includes the first rendered paragraphs equal to this number.
	FreeHTML template.HTML

	// DomainHTML stores HTML pre-rendered at load for custom domain contexts.
	// Key = normalized domain host (e.g., "foo.com"), "" for the main domain.
	// Only populated for the hosts the note has routes on, plus "", and only
	// where wikilinks differ in that context. Read it through HTMLForHost.
	DomainHTML map[string]template.HTML `json:"-"`

	// lazyDomainHTML renders the hosts DomainHTML leaves out on first use,
	// see HTMLForHost.
	lazyDomainHTML *lazyDomainHTML

	Permalink string
	IsIndex   bool

	PermalinkOriginal string

	// AlternatePermalinks holds non-canonical URL variants for redirect support.
	// Keys are URLNormalizationMethod values, values are the transliterated paths.
	// nil for slug-based notes (no transliteration variants).
	AlternatePermalinks map[URLNormalizationMethod]string `json:"-"`

	Free          bool // without the paywall
	ExcludeSearch bool // search: false in frontmatter
	NoIndex       bool // noindex: true in frontmatter: kept out of search engines, sitemap.xml and feeds
	Redirect      *string

	Description *string // meta description for SEO

	// Aliases are the frontmatter aliases (Obsidian alternative names).
	Aliases []string

	InLinks         map[string]struct{} // permlinks of notes linking to this note
	RawMeta         map[string]interface{}
	OriginalRawMeta map[string]interface{} // RawMeta before patches, used to re-apply patches correctly on cached reloads

	ResolvedLinks map[string]string // local link to absolute link mapping

	SubgraphNames []string
	Subgraphs     map[string]*NoteSubgraph `json:"-"`

	Assets map[string]struct{}

	AssetReplaces map[string]*NoteAssetReplace

	ReadingTime       int // in minutes
	ReadingComplexity int // 0 - easy, 1 - medium, 2 - hard

	Headings NoteViewHeadings // extracted from AST

	Charts []NoteViewChart // extracted from ```chart fenced blocks

	// TaskList holds GFM task checkboxes extracted from the AST, in document
	// order (index i = i-th rendered checkbox). Drives the admin task-list
	// widget on note pages.
	TaskList []NoteViewTaskItem

	// CodeLanguages is the set of fenced-code-block languages present in the
	// note (lowercased). Drives conditional loading of per-language client
	// widgets (e.g. mermaid). Charts have their own typed extraction (Charts).
	CodeLanguages map[string]bool

	HeadingCount map[string]int // for id generation

	TOCDisplay int // TOCDisplayAuto, TOCDisplayShow, TOCDisplayHide - from meta

	EmbededClass string

	Warnings                  []NoteWarning
	AppliedFrontmatterPatches []AppliedFrontmatterPatch

	FirstImage *string

	Layout string

	Slug string // custom URL override from YAML metadata

	// MCP (Model Context Protocol) fields
	MCPMethod      string // method name for MCP tools/list
	MCPDescription string // description for MCP tools/list
	MCPName        string // server name an instructions note gives the initialize result

	MCPFederationKBURL      string
	MCPFederationKBID       string
	MCPFederationKBMaxDepth int
	// MCPFederationKBPath is the page of the neighbour a guest lands on.
	MCPFederationKBPath string

	// RSS feed fields from frontmatter.
	RSSTitle       string
	RSSDescription string

	// JSON-LD / structured-data fields from frontmatter.
	Author    string    // frontmatter "author"
	UpdatedAt time.Time // frontmatter "updated"/"modified"/"updated_at"; zero if unset
	Tags      []string  // frontmatter "tags" (else "keywords")

	// Routes holds the parsed routes for this note.
	// Populated from frontmatter "route" (string) or "routes" ([]string).
	// Does NOT affect Permalink or nv.Map. Only populates RouteMap.
	Routes []ParsedRoute

	// Lang is the explicit language of this note (e.g., "en", "ru", "zh").
	// Parsed from frontmatter "lang" field.
	Lang string

	// LangRedirectTargets are raw wikilink targets from frontmatter "lang_redirect".
	// Intermediate values resolved to LangRedirects during post-load processing.
	LangRedirectTargets []string

	// LangRedirects are the resolved language alternatives for this note.
	// Populated by the loader after all notes are registered.
	// Only set on hub pages (pages that declare lang_redirect).
	LangRedirects []LangRedirect

	// LangGroup links this note to its language group (hub + all versions).
	// Set on both hub page and each target page during post-load processing.
	LangGroup *LangGroup

	// LangAlternatives is a convenience map: lang code -> *NoteView.
	// Built from LangGroup during post-load processing.
	// Populated on both hub page and each target page.
	// Does NOT include the current note itself.
	LangAlternatives map[string]*NoteView `json:"-"`

	// Canvas holds the parsed Obsidian canvas structure for .canvas files.
	// Parsed once at load time; nil for non-canvas notes or on parse error.
	Canvas *obsidiancanvas.Canvas `json:"-"`

	// Vector embedding for semantic search (loaded separately)
	Embedding []float32 `json:"-"`
}

type NoteSubgraph struct {
	Name          string
	Home          *NoteView
	Sidebar       *NoteView
	RequireSignin bool
}

type NoteViews struct {
	// Warning: this map may contain the same note under different URLs!
	// (For example: I spent an hour debugging a link resolution issue, and it turned out they were resolved twice.)
	// Map is indexed by note.Permalink (e.g. "/search_astronomy").
	// Warning: may contain the same note under different URLs!
	Map map[string]*NoteView // TODO: rename to PermalinkMap

	// PathMap is indexed by note.Path aka np.value (e.g. "search_astronomy.md").
	// Use this when looking up notes by file path (e.g. from note_version_chunks).
	PathMap map[string]*NoteView

	List []*NoteView

	// BasenameMap maps lowercase filename (without extension) to notes.
	// Used for Obsidian-style global wikilink resolution.
	// Candidate slices are sorted by path depth (shallowest first),
	// then lexicographically by path — see mdloader buildBasenameIndex.
	BasenameMap map[string][]*NoteView `json:"-"`

	// NameMap maps a NormalizeName'd title or alias to its notes; search uses
	// it to promote a note whose name the query spells out exactly.
	NameMap map[string][]*NoteView `json:"-"`

	// Generation is the noteloader Load that published these views; 0 for
	// views it has not published.
	Generation uint64 `json:"-"`

	// WikilinkResolution selects the bare-wikilink resolution strategy.
	// Zero value ("") means the default scoped ladder.
	WikilinkResolution WikilinkResolution `json:"-"`

	Sitemap []byte `json:"-"`

	// SitemapGzip is Sitemap gzipped once at load, so the endpoint skips
	// per-request compression.
	SitemapGzip []byte `json:"-"`

	Subgraphs map[string]*NoteSubgraph `json:"-"`

	MCPFederationNotes []*MCPFederationNote `json:"-"`

	// RSSFeeds lists the visible notes whose content_type is an RSS feed,
	// computed once per load for <link rel="alternate"> autodiscovery.
	RSSFeeds []RSSFeedLink `json:"-"`

	// RouteMap indexes notes by host -> path -> *NoteView.
	// host="" for main domain alias routes.
	// host="foo.com" for custom domain routes.
	// Only notes with explicit "route"/"routes" frontmatter are indexed here.
	RouteMap map[string]map[string]*NoteView

	// DomainSitemaps stores pre-generated sitemaps for each custom domain.
	// Key = normalized domain (e.g., "foo.com").
	DomainSitemaps map[string][]byte `json:"-"`

	// DomainSitemapsGzip holds the gzipped DomainSitemaps, same keys.
	DomainSitemapsGzip map[string][]byte `json:"-"`

	// customDomainRoutes is a reverse index: noteID -> first custom domain route.
	// Populated during RegisterNoteRoutes. Used by ResolveFullURL.
	customDomainRoutes map[int64]struct{ Host, Path string }

	Version string

	// LayoutSections holds vault-based layout section files (header/footer/sidebar)
	// that declare glob patterns for automatic matching.
	// Collected during Load() from notes with {section}_includes frontmatter fields.
	LayoutSections []LayoutSectionEntry `json:"-"`

	navLinks *sync.Map // *NoteView -> []NoteNavLink, see NavLinks
}

// RSSFeedLink is a single discovered RSS feed, rendered as a
// <link rel="alternate" type="application/rss+xml"> autodiscovery tag.
type RSSFeedLink struct {
	Title string
	Href  string
}

// LayoutSectionEntry represents a vault note that acts as a layout section
// (header, footer, left_sidebar, or right_sidebar) for matching notes.
type LayoutSectionEntry struct {
	NotePath        string   // path to the layout note file
	Section         string   // "header", "footer", "left_sidebar", "right_sidebar"
	Includes        []string // glob patterns for matching
	Excludes        []string // glob patterns for exclusion
	IncludeProperty string   // only match notes with this frontmatter key
	ExcludeProperty string   // skip notes with this frontmatter key
	Priority        int      // higher wins when multiple files match
}

func (n *NoteView) HTMLString() string {
	return string(n.HTML)
}

func (n *NoteView) ID() string {
	return n.Permalink
}

func (n *NoteView) Ast() ast.Node {
	return n.ast
}

func (n *NoteView) AddWarning(level NoteWarningLevel, message string, args ...any) {
	n.Warnings = append(n.Warnings, NoteWarning{
		Level:   level,
		Message: fmt.Sprintf(message, args...),
	})
}

// AddValidatorWarning is AddWarning for a message produced by the validate pass.
func (n *NoteView) AddValidatorWarning(validator string, level NoteWarningLevel, message string, args ...any) {
	n.Warnings = append(n.Warnings, NoteWarning{
		Level:     level,
		Message:   fmt.Sprintf(message, args...),
		Validator: validator,
	})
}

func normalizeURLPart(s string) string {
	if len(s) == 0 {
		return ""
	}

	res := strings.ToLower(s)

	var b strings.Builder
	for _, r := range res {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}

	res = b.String()
	res = multiUnderscoreRE.ReplaceAllString(res, "_")
	res = strings.Trim(res, "_")

	if s[0] == '_' {
		res = "_" + res
	}

	return res
}

// PermalinkEncoded returns percent-encoded Permalink for HTTP output
// (Location headers, sitemap, template hrefs).
func (n *NoteView) PermalinkEncoded() string {
	return PermalinkEncode(n.Permalink)
}

// preparePermalinkFromSlug handles custom slug URL override.
// Slug-based notes store Permalink as decoded unicode (no percent-encoding).
// No AlternatePermalinks — slugs bypass transliteration entirely.
func (n *NoteView) preparePermalinkFromSlug() {
	if strings.HasPrefix(n.Slug, "/") {
		// Absolute slug - use as full path
		n.IsIndex = strings.HasSuffix(n.Slug, "/index") || strings.HasSuffix(n.Slug, "/_index")
		n.Permalink = n.Slug
		n.PermalinkOriginal = n.Slug
		return
	}

	// Relative slug - replace only the filename, keep directory
	dir := filepath.Dir(n.Path)
	if dir == "." {
		dir = ""
	}

	var fullPath string
	if dir == "" {
		fullPath = "/" + n.Slug
	} else {
		fullPath = "/" + dir + "/" + n.Slug
	}

	n.IsIndex = strings.HasSuffix(n.Slug, "/index") || strings.HasSuffix(n.Slug, "/_index")
	n.Permalink = fullPath
	n.PermalinkOriginal = fullPath
}

// PreparePermalink normalizes the note path into a canonical URL using the given method.
// It also computes AlternatePermalinks for all other transliteration methods (for redirect support).
func (n *NoteView) PreparePermalink(method URLNormalizationMethod) {
	// If slug is set in metadata, use it instead of normalizing path
	if n.Slug != "" {
		n.preparePermalinkFromSlug()
		return
	}

	// Default behavior: normalize path with transliteration
	link := n.Path

	// Remove .md extension if present
	if len(link) > 3 && link[len(link)-3:] == ".md" {
		link = link[:len(link)-3]
	}

	// Split path into parts
	parts := strings.Split(link, "/")
	newParts := make([]string, 0, len(parts))

	for idx, part := range parts {
		if part == "" {
			continue
		}

		// Normalize each part of the path
		np := normalizeURLPart(part)
		if np == "" {
			continue
		}

		isLast := idx == len(parts)-1
		if isLast && (np == "index" || np == "_index") {
			n.IsIndex = true
			break
		}

		newParts = append(newParts, np)
	}

	n.PermalinkOriginal = "/" + strings.Join(newParts, "/")
	n.Permalink = method.Apply(n.PermalinkOriginal)

	// Compute alternate URL variants for redirect support.
	// Only store variants that differ from the canonical Permalink and PermalinkOriginal.
	allVariants := AllURLVariants(n.PermalinkOriginal)
	alternates := make(map[URLNormalizationMethod]string)
	for m, v := range allVariants {
		if v != n.Permalink && v != n.PermalinkOriginal {
			alternates[m] = v
		}
	}
	if len(alternates) > 0 {
		n.AlternatePermalinks = alternates
	}
}

func (n *NoteView) IsHomePage() bool {
	for _, subgraph := range n.SubgraphNames {
		if n.Permalink == "/"+subgraph {
			return true
		}
	}

	return false
}

func (n *NoteView) SetAst(node ast.Node) {
	n.ast = node
}

// TOC returns the table of contents headings based on the TOCDisplay setting.
func (n *NoteView) TOC() NoteViewHeadings {
	switch n.TOCDisplay {
	case TOCDisplayHide:
		return NoteViewHeadings{}
	case TOCDisplayShow:
		return n.Headings
	case TOCDisplayAuto:
		// Auto mode: show TOC if:
		// - There are 5 or more headings, OR
		// - Reading time is 2 minutes or more
		if len(n.Headings) >= 5 || n.ReadingTime >= 2 {
			return n.Headings
		}
		return NoteViewHeadings{}
	default:
		return NoteViewHeadings{}
	}
}

// HeadingAnchor returns the id of the heading a link fragment points to,
// matched the way templates' Section() matches: exact text, then text ignoring
// case and extra spaces, then the id itself.
func (n *NoteView) HeadingAnchor(fragment string) (string, bool) {
	normalized := NormalizeHeadingTitle(fragment)
	matchers := []func(NoteViewHeading) bool{
		func(h NoteViewHeading) bool { return h.Text == fragment },
		func(h NoteViewHeading) bool { return NormalizeHeadingTitle(h.Text) == normalized },
		func(h NoteViewHeading) bool { return h.ID == fragment },
	}

	for _, match := range matchers {
		for _, heading := range n.Headings {
			if match(heading) {
				return heading.ID, true
			}
		}
	}

	return "", false
}

// NormalizeHeadingTitle folds a heading title for lookup: lower case,
// whitespace collapsed.
func NormalizeHeadingTitle(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(title), " "))
}

func (n *NoteView) ExtractSubgraphs() error {
	subgraphs := make(map[string]struct{})

	err := extractSubgraphs(subgraphs, n.RawMeta["subgraph"])
	if err != nil {
		return fmt.Errorf("error extracting subgraph: %w", err)
	}

	err = extractSubgraphs(subgraphs, n.RawMeta["subgraphs"])
	if err != nil {
		return fmt.Errorf("error extracting subgraphs: %w", err)
	}

	res := make([]string, 0, len(subgraphs))

	for k := range subgraphs {
		res = append(res, k)
	}

	n.SubgraphNames = res

	return nil
}

func (n *NoteView) ExtractMetaData() error {
	var err error

	n.Redirect, err = n.extractString("redirect")
	if err != nil {
		// TODO: add this error to warnings
		return err
	}

	n.Description, err = n.extractString("description")
	if err != nil {
		return err
	}

	n.Aliases = n.extractAliases()

	n.extractReadingTime()

	err = n.extractReadingComplexity()
	if err != nil {
		return err
	}

	n.extractHeadingsAndGenerateIDs()

	n.extractCharts()

	n.extractCodeLanguages()

	n.extractTaskList()

	n.extractTOCDisplay()

	n.extractEmbededClass()

	n.extractLayout()

	n.extractMCPFields()
	n.extractMCPFederationFields()

	n.extractRSSFields()

	n.extractJSONLDFields()

	n.Routes = n.ExtractRoutes()

	n.extractLang()
	n.extractLangRedirectTargets()

	if v, ok := n.RawMeta["search"].(bool); ok && !v {
		n.ExcludeSearch = true
	}

	n.NoIndex = n.RawMeta["noindex"] == true

	return nil
}

func (n *NoteView) extractMCPFields() {
	if method, ok := n.RawMeta["mcp_method"].(string); ok {
		n.MCPMethod = method
	}
	if desc, ok := n.RawMeta["mcp_description"].(string); ok {
		n.MCPDescription = desc
	}
	if name, ok := n.RawMeta["mcp_name"].(string); ok {
		n.MCPName = name
	}
}

func (n *NoteView) extractRSSFields() {
	if title, ok := n.RawMeta["rss_title"].(string); ok {
		n.RSSTitle = title
	}
	if desc, ok := n.RawMeta["rss_description"].(string); ok {
		n.RSSDescription = desc
	}
}

func (n *NoteView) extractLang() {
	if lang, ok := n.RawMeta["lang"].(string); ok {
		n.Lang = strings.ToLower(strings.TrimSpace(lang))
	}
}

func (n *NoteView) extractLangRedirectTargets() {
	raw, ok := n.RawMeta["lang_redirect"]
	if !ok {
		return
	}

	strip := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimPrefix(s, "[[")
		s = strings.TrimSuffix(s, "]]")
		return strings.TrimSpace(s)
	}

	switch val := raw.(type) {
	case string:
		if target := strip(val); target != "" {
			n.LangRedirectTargets = append(n.LangRedirectTargets, target)
		}
	case []interface{}:
		for _, item := range val {
			if s, sOk := item.(string); sOk {
				if target := strip(s); target != "" {
					n.LangRedirectTargets = append(n.LangRedirectTargets, target)
				}
			}
		}
	default:
		n.AddWarning(NoteWarningWarning,
			"invalid lang_redirect type: %T, must be string or []string", raw)
	}
}

func (n *NoteView) extractLayout() {
	layout, ok := n.RawMeta["layout"]
	if ok {
		layoutStr, isString := layout.(string)
		if isString {
			n.Layout = layoutStr
		} else {
			n.Warnings = append(n.Warnings, NoteWarning{
				Level:   NoteWarningWarning,
				Message: fmt.Sprintf("invalid layout type: %T, must be string", layout),
			})
		}
	}
}

var classRE = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
var multiUnderscoreRE = regexp.MustCompile(`_+`)

func (n *NoteView) extractEmbededClass() {
	valueI, ok := n.RawMeta["embed_class"]
	if ok {
		value, isString := valueI.(string)
		if isString {
			n.EmbededClass = classRE.ReplaceAllString(value, "_")
		}
	}
}

func (n *NoteView) extractReadingTime() {
	if len(n.Content) == 0 {
		n.ReadingTime = 0
		return
	}

	// Check if reading time is set in metadata
	if readingTimeI, ok := n.RawMeta["reading_time"]; ok {
		switch rt := readingTimeI.(type) {
		case int:
			n.ReadingTime = rt
			return
		case float64:
			n.ReadingTime = int(rt)
			return
		case string:
			// Try to parse string as number
			if rt != "" {
				var parsedTime int
				if _, err := fmt.Sscanf(rt, "%d", &parsedTime); err == nil {
					n.ReadingTime = parsedTime
					return
				}
			}
		}
	}

	// Short-circuit for short content: ~1000 chars per minute
	estimatedTime := len(n.Content) / 1000
	if estimatedTime <= 4 {
		if estimatedTime < 1 {
			estimatedTime = 1
		}
		n.ReadingTime = estimatedTime
		return
	}

	// For longer content, count words (single-pass, no allocations)
	wordCount := countWordsForReadingTime(string(n.Content))

	// Average reading speed: 200 words per minute
	readingTime := (wordCount + 199) / 200
	if readingTime < 1 {
		readingTime = 1
	}

	n.ReadingTime = readingTime
}

func (n *NoteView) extractReadingComplexity() error {
	// Default complexity is 0 (easy)
	n.ReadingComplexity = 0

	// Check if reading complexity is set in metadata
	complexityI, ok := n.RawMeta["complexity"]
	if !ok {
		// Also check for "reading_complexity" key
		complexityI, ok = n.RawMeta["reading_complexity"]
		if !ok {
			return nil
		}
	}

	switch complexity := complexityI.(type) {
	case int:
		if complexity >= 0 && complexity <= 2 {
			n.ReadingComplexity = complexity
		} else {
			return fmt.Errorf("invalid reading complexity: %d, must be 0 (easy), 1 (medium), or 2 (hard)", complexity)
		}
	case float64:
		complexityInt := int(complexity)
		if complexityInt >= 0 && complexityInt <= 2 {
			n.ReadingComplexity = complexityInt
		} else {
			return fmt.Errorf("invalid reading complexity: %f, must be 0 (easy), 1 (medium), or 2 (hard)", complexity)
		}
	case string:
		switch strings.ToLower(complexity) {
		case "easy", "0":
			n.ReadingComplexity = 0
		case "medium", "1":
			n.ReadingComplexity = 1
		case "hard", "2":
			n.ReadingComplexity = 2
		default:
			return fmt.Errorf("invalid reading complexity: %s, must be 'easy', 'medium', 'hard', or 0-2", complexity)
		}
	default:
		return fmt.Errorf("invalid reading complexity type: %T, must be int, float64, or string", complexity)
	}

	return nil
}

func (n *NoteView) extractTOCDisplay() {
	// Default to auto
	n.TOCDisplay = TOCDisplayAuto

	// Check if toc is set in metadata
	tocI, ok := n.RawMeta["toc"]
	if !ok {
		return
	}

	switch toc := tocI.(type) {
	case string:
		switch strings.ToLower(toc) {
		case "auto":
			n.TOCDisplay = TOCDisplayAuto
		case "show", "true", "yes":
			n.TOCDisplay = TOCDisplayShow
		case "hide", "false", "no":
			n.TOCDisplay = TOCDisplayHide
		}
	case bool:
		if toc {
			n.TOCDisplay = TOCDisplayShow
		} else {
			n.TOCDisplay = TOCDisplayHide
		}
	}
}

var onlyCharsRE = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// generateHeadingID never returns an id in taken, so an id the author set
// with {#id} wins and the generated one moves on to the next suffix.
func (n *NoteView) generateHeadingID(headingText string, taken map[string]bool) string {
	base := rl2.Translit(headingText)
	base = onlyCharsRE.ReplaceAllString(base, "_")
	base = strings.ToLower(base)

	if n.HeadingCount == nil {
		n.HeadingCount = make(map[string]int)
	}

	for {
		n.HeadingCount[base]++

		id := base
		if n.HeadingCount[base] > 1 {
			id = fmt.Sprintf("%s-%d", base, n.HeadingCount[base])
		}

		if !taken[id] {
			return id
		}
	}
}

func headingIDsSetByAuthor(doc ast.Node) map[string]bool {
	taken := make(map[string]bool)

	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || node.Kind() != ast.KindHeading {
			return ast.WalkContinue, nil
		}

		if rawID, ok := node.AttributeString("id"); ok {
			if id, isBytes := rawID.([]byte); isBytes {
				taken[string(id)] = true
			}
		}

		return ast.WalkContinue, nil
	})

	return taken
}

func (n *NoteView) extractHeadingsAndGenerateIDs() {
	n.Headings = nil

	if n.ast == nil {
		return
	}

	taken := headingIDsSetByAuthor(n.ast)

	_ = ast.Walk(n.ast, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}

		if heading, ok := node.(*ast.Heading); ok {
			headingText := extractHeadingText(n.Content, heading)
			if headingText != "" {
				var id string

				rawID, _ := node.AttributeString("id")
				if authorID, isBytes := rawID.([]byte); isBytes {
					id = string(authorID)
				} else {
					id = n.generateHeadingID(headingText, taken)
					node.SetAttributeString("id", []byte(id))
				}

				n.Headings = append(n.Headings, NoteViewHeading{
					Text:  headingText,
					Level: heading.Level,
					ID:    id,
				})
			}
		}

		return ast.WalkContinue, nil
	})

	n.Headings.Normalize()
}

func (nv NoteViewHeadings) Normalize() {
	if len(nv) == 0 {
		return
	}

	// Collect all unique levels that exist
	existingLevels := make(map[int]bool)
	for _, heading := range nv {
		existingLevels[heading.Level] = true
	}

	// Create sorted slice of existing levels
	var levels []int
	for level := range existingLevels {
		levels = append(levels, level)
	}

	// Sort levels in ascending order
	for i := 0; i < len(levels); i++ {
		for j := i + 1; j < len(levels); j++ {
			if levels[j] < levels[i] {
				levels[i], levels[j] = levels[j], levels[i]
			}
		}
	}

	// Create mapping from old level to new level
	levelMapping := make(map[int]int)
	for i, oldLevel := range levels {
		levelMapping[oldLevel] = i + 1 // Start from 1
	}

	// Apply the mapping to all headings
	for i := range nv {
		nv[i].Level = levelMapping[nv[i].Level]
	}
}

func extractHeadingText(source []byte, heading *ast.Heading) string {
	var text strings.Builder

	for child := heading.FirstChild(); child != nil; child = child.NextSibling() {
		extractTextFromNode(source, child, &text)
	}

	return strings.TrimSpace(text.String())
}

func extractTextFromNode(source []byte, node ast.Node, text *strings.Builder) {
	switch n := node.(type) {
	case *ast.Text:
		text.Write(n.Segment.Value(source))
	case *ast.String:
		text.Write(n.Value)
	default:
		// For other node types (like links, emphasis, etc.), extract text from children
		for child := n.FirstChild(); child != nil; child = child.NextSibling() {
			extractTextFromNode(source, child, text)
		}
	}
}

func (n *NoteView) extractString(key string) (*string, error) {
	description, ok := n.RawMeta[key]
	// A key with no value (`description:`, `null`, `~`) means "not set".
	if !ok || description == nil {
		return nil, nil
	}

	str, ok := description.(string)
	if !ok {
		return nil, fmt.Errorf("invalid %s type: %T", key, description)
	}

	return &str, nil
}

// extractAliases reads "aliases" (or the singular "alias") as a list or a
// single string, the forms Obsidian accepts; other values are ignored.
func (n *NoteView) extractAliases() []string {
	raw, ok := n.RawMeta["aliases"]
	if !ok {
		raw = n.RawMeta["alias"]
	}

	var values []any
	switch v := raw.(type) {
	case string:
		values = []any{v}
	case []any:
		values = v
	}

	var aliases []string
	for _, v := range values {
		if s, isStr := v.(string); isStr && strings.TrimSpace(s) != "" {
			aliases = append(aliases, strings.TrimSpace(s))
		}
	}
	return aliases
}

// NormalizeName folds a note name or query for exact-name matching: NFC,
// lower case, ё→е, whitespace collapsed.
func NormalizeName(s string) string {
	s = strings.ToLower(norm.NFC.String(s))
	s = strings.ReplaceAll(s, "ё", "е")
	return strings.Join(strings.Fields(s), " ")
}

func (n *NoteView) ExtractTitle() string {
	// Detect a leading H1 regardless of frontmatter so the template can suppress
	// its own title heading and avoid rendering it twice.
	docTitle := n.leadingH1Text()
	n.HasH1 = docTitle != ""

	// Frontmatter title wins for the title value (used in <title>, links, sidebar);
	// the visible heading still comes from the body H1 when present.
	if title, ok := n.RawMeta["title"]; ok {
		if str, sOk := title.(string); sOk {
			return str
		}
	}

	if docTitle != "" {
		return docTitle
	}

	if !strings.HasSuffix(n.Path, ".md") {
		return ""
	}
	return filepath.Base(n.Path[:len(n.Path)-len(".md")])
}

// leadingH1Text returns the text of the first H1 heading at the start of the
// content, or "" if the note doesn't begin with one.
func (n *NoteView) leadingH1Text() string {
	if n.Ast() == nil {
		return ""
	}

	nodeCount := 0
	docTitle := ""
	ast.Walk(n.Ast(), func(node ast.Node, entering bool) (ast.WalkStatus, error) { //nolint:errcheck,gosec // ast.Walk callback never errors
		if !entering {
			return ast.WalkContinue, nil
		}

		nodeCount++
		if nodeCount > 5 {
			return ast.WalkStop, nil
		}

		if node.Kind() == ast.KindHeading {
			heading := node.(*ast.Heading) //nolint:errcheck // type assertion is safe: KindHeading always yields *ast.Heading
			if heading.Level != 1 {
				return ast.WalkContinue, nil
			}
			docTitle = extractHeadingText(n.Content, heading)
			return ast.WalkStop, nil
		}

		return ast.WalkContinue, nil
	})

	return docTitle
}

func NewNoteViews() *NoteViews {
	return &NoteViews{
		Map:                make(map[string]*NoteView),
		PathMap:            make(map[string]*NoteView),
		Subgraphs:          make(map[string]*NoteSubgraph),
		RouteMap:           make(map[string]map[string]*NoteView),
		DomainSitemaps:     make(map[string][]byte),
		DomainSitemapsGzip: make(map[string][]byte),
		customDomainRoutes: make(map[int64]struct{ Host, Path string }),
		navLinks:           &sync.Map{},
	}
}

// Copy is nil-safe: before the first notes load the snapshot is nil and
// scrape-time readers (metrics) must not panic.
func (nv *NoteViews) Copy() *NoteViews {
	if nv == nil {
		return nil
	}
	res := *nv
	return &res
}

func (nv *NoteViews) ResolveURL(note *NoteView) string {
	return note.Permalink
}

// ResolveFullURL returns the full URL for a note.
// If the note has a custom domain route, the first one is used with the scheme
// derived from publicURL. Otherwise falls back to publicURL + note.Permalink.
func (nv *NoteViews) ResolveFullURL(note *NoteView, publicURL string) string {
	if r, ok := nv.customDomainRoutes[note.PathID]; ok {
		scheme := "https"
		if strings.HasPrefix(publicURL, "http://") {
			scheme = "http"
		}
		return scheme + "://" + r.Host + r.Path
	}
	return publicURL + note.Permalink
}

func (nv *NoteViews) ExtractNoteList() {
	nv.List = make([]*NoteView, 0, len(nv.Map))

	keys := make([]string, 0, len(nv.Map))

	// the Map can contains different paths for same note,
	// so we need to extract unique notes by ids.
	ids := make(map[int64]struct{})

	for k := range nv.Map {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	for _, k := range keys {
		_, exists := ids[nv.Map[k].PathID]
		if exists {
			continue
		}

		ids[nv.Map[k].PathID] = struct{}{}

		nv.List = append(nv.List, nv.Map[k])
	}
}

func (nv *NoteViews) ExtractSubgraphs() {
	for _, page := range nv.Map {
		for _, ps := range page.SubgraphNames {
			_, ok := nv.Subgraphs[ps]
			if !ok {
				nv.Subgraphs[ps] = &NoteSubgraph{
					Name: ps,
				}
			}

			page.Subgraphs[ps] = nv.Subgraphs[ps]
		}
	}

	for name, subgraph := range nv.Subgraphs {
		sidebarPath := fmt.Sprintf("/_sidebar_%s", name)
		sidebar, ok := nv.Map[sidebarPath]
		if ok {
			subgraph.Sidebar = sidebar
		}

		homePathVariants := []string{
			fmt.Sprintf("/_index_%s", name),
			fmt.Sprintf("/_home_%s", name),
			fmt.Sprintf("/%s", name),
		}

		for _, homePath := range homePathVariants {
			home, homeOk := nv.Map[homePath]
			if homeOk {
				subgraph.Home = home
				break
			}
		}
	}
}

func (nvs *NoteViews) HomePages(note *NoteView) []*NoteView {
	var res []*NoteView

	for _, ps := range note.SubgraphNames {
		subgraph, ok := nvs.Subgraphs[ps]
		if !ok {
			continue
		}

		if subgraph.Home != nil {
			res = append(res, subgraph.Home)
		}
	}

	return res
}

// Sidebars returns the sidebar for a given path.
// Looking path: note meta "sidebar" path to md, "_sidebar_<subgraph>.md", "_sidebar.md".
func (nvs *NoteViews) Sidebars(note *NoteView) []*NoteView {
	sidebarI, sidebarOk := note.RawMeta["sidebar"]
	if sidebarOk {
		switch s := sidebarI.(type) {
		case string:
			noteSidebar, ok := nvs.Map[s]
			if ok {
				return []*NoteView{noteSidebar}
			}
		case bool:
			if !s {
				return nil
			}
		}
	}

	var res []*NoteView

	for _, ps := range note.SubgraphNames {
		subgraph, ok := nvs.Subgraphs[ps]
		if !ok {
			continue
		}

		if subgraph.Sidebar != nil {
			res = append(res, subgraph.Sidebar)
		}
	}

	// without subgraph sidebars then try to use the default sidebar
	if len(res) == 0 {
		sidebar, ok := nvs.Map["/_sidebar"]
		if ok {
			return append(res, sidebar)
		}
	}

	return res
}

// ResolveWikilinkTarget resolves a wikilink target string to a NoteView:
// relative paths, bare-basename lookup (scoped ladder, see pickBareCandidate
// and WikilinkResolution), and directory-walk for paths containing "/".
// Returns nil when the target cannot be resolved.
func (nvs *NoteViews) ResolveWikilinkTarget(source *NoteView, target string) *NoteView {
	// Branch 1: Explicit relative paths (./file or ../file).
	if strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") {
		if source == nil {
			return nil
		}
		dir := filepath.Dir(source.Path)
		if dir == "." {
			dir = ""
		}
		resolvedPath := filepath.Clean(filepath.Join(dir, target))
		if pp, found := nvs.PathMap[resolvedPath+".md"]; found {
			return pp
		}
		if pp, found := nvs.PathMap[resolvedPath]; found {
			return pp
		}
		return nil
	}

	// Branch 2: Simple filename (no path separator) — basename lookup with the
	// scoped ladder (same folder → same language → global shallowest).
	if !strings.Contains(target, "/") {
		targetBasename := strings.ToLower(target)
		return nvs.pickBareCandidate(source, nvs.BasenameMap[targetBasename])
	}

	// Branch 3: Path with "/" — relative path resolution (walk up directory tree).
	if source == nil {
		return nil
	}
	dir := filepath.Dir(source.Path)
	if dir == "." {
		dir = ""
	}
	dirParts := strings.Split(dir, "/")
	for i := len(dirParts); i >= 0; i-- {
		targetParts := append([]string{}, dirParts[:i]...)
		targetParts = append(targetParts, target)
		targetPermalink := strings.Join(targetParts, "/")
		if pp, found := nvs.PathMap[targetPermalink+".md"]; found {
			return pp
		}
		if pp, found := nvs.PathMap[targetPermalink]; found {
			return pp
		}
	}
	return nil
}

// ResolveLangRedirectTarget resolves a lang_redirect wikilink. A lang_redirect
// crosses languages by definition, so a bare target must never resolve to the
// source note itself nor to a same-language sibling (which the scoped ladder's
// same-folder step would otherwise pick — e.g. bare [[_index]] from
// ru/_index.md resolving to itself instead of the root en index).
//
// Explicit paths ([[folder/Name]], [[./Name]]) stay fully deterministic and are
// delegated unchanged. Only bare targets get the source/same-lang exclusion,
// applied deterministically before the ladder runs.
func (nvs *NoteViews) ResolveLangRedirectTarget(source *NoteView, target string) *NoteView {
	if strings.Contains(target, "/") || strings.HasPrefix(target, ".") {
		return nvs.ResolveWikilinkTarget(source, target)
	}

	candidates := nvs.BasenameMap[strings.ToLower(target)]
	srcLang := noteLang(source)
	filtered := filterNotes(candidates, func(c *NoteView) bool {
		if c == source {
			return false
		}
		return srcLang == "" || noteLang(c) != srcLang
	})
	return nvs.pickBareCandidate(source, filtered)
}

// func (nv NoteViews) Subgraphs() ([]string, error) {
// 	subgraphs := make(map[string]struct{})
//
// 	for _, page := range nv.Map {
// 		for _, ps := range page.Subgraphs {
// 			subgraphs[ps] = struct{}{}
// 		}
// 	}
//
// 	res := make([]string, 0, len(subgraphs))
//
// 	for k := range subgraphs {
// 		res = append(res, k)
// 	}
//
// 	return res, nil
// }

func extractSubgraphs(target map[string]struct{}, val interface{}) error {
	switch val := val.(type) {
	case string:
		target[val] = struct{}{}
	case []interface{}:
		for _, v := range val {
			if vStr, ok := v.(string); ok {
				target[vStr] = struct{}{}
			} else {
				return fmt.Errorf("invalid subgraph type: %T", v)
			}
		}
	case nil:
		return nil
	default:
		return fmt.Errorf("invalid subgraph type: %T", val)
	}

	return nil
}

func (nv NoteViews) VisibleList() []*NoteView {
	views := []*NoteView{}

	for _, note := range nv.List {
		if strings.Contains(note.Permalink, "/_") {
			continue
		}

		views = append(views, note)
	}

	return views
}

func (nv NoteViews) IDMap() map[int64]*NoteView {
	idMap := make(map[int64]*NoteView, len(nv.Map))

	for _, page := range nv.Map {
		idMap[page.PathID] = page
	}

	return idMap
}

func (nv NoteViews) GetByPathID(id int64) *NoteView {
	for _, note := range nv.Map {
		if note.PathID == id {
			return note
		}
	}

	return nil
}

func (nv NoteViews) GetByVersionID(id int64) *NoteView {
	for _, note := range nv.Map {
		if note.VersionID == id {
			return note
		}
	}

	return nil
}

func (nv NoteViews) GetByPath(v string) *NoteView {
	note, ok := nv.Map[v]
	if !ok {
		return nil
	}

	return note
}

func (nv *NoteViews) Warnings() map[string][]NoteWarning {
	res := make(map[string][]NoteWarning)

	for _, note := range nv.List {
		if len(note.Warnings) == 0 {
			continue
		}

		res[note.Permalink] = append(res[note.Permalink], note.Warnings...)
	}

	return res
}

func (nv *NoteViews) RegisterNote(note *NoteView) {
	nv.Map[note.Permalink] = note
	nv.Map[note.PermalinkOriginal] = note
	nv.PathMap[note.Path] = note

	// Register alternate permalink variants for redirect support.
	for _, v := range note.AlternatePermalinks {
		if existing, ok := nv.Map[v]; ok && existing != note {
			// Collision: two different notes produce the same alternate URL.
			// Last-writer-wins; log would go here if logger were available.
			_ = existing
		}
		nv.Map[v] = note
	}

	if note.IsIndex {
		if note.Permalink == "/" {
			nv.Map["/index"] = note
		} else {
			nv.Map[note.Permalink+"/index"] = note
		}
	}

	nv.RegisterNoteRoutes(note)
}

// GetByRoute looks up a note by host and path in RouteMap.
func (nv *NoteViews) GetByRoute(host, path string) *NoteView {
	routes, ok := nv.RouteMap[host]
	if !ok {
		return nil
	}
	return routes[path]
}

// RegisterNoteRoutes populates RouteMap for a note.
// Nil-safe: initializes RouteMap if needed.
func (nv *NoteViews) RegisterNoteRoutes(note *NoteView) {
	if len(note.Routes) == 0 {
		return
	}
	if nv.RouteMap == nil {
		nv.RouteMap = make(map[string]map[string]*NoteView)
	}
	for _, r := range note.Routes {
		if nv.RouteMap[r.Host] == nil {
			nv.RouteMap[r.Host] = make(map[string]*NoteView)
		}
		// Empty Path means "use note's own Permalink" (set when user writes "foo.com" without path).
		path := r.Path
		if path == "" {
			path = note.Permalink
		}
		nv.RouteMap[r.Host][path] = note
		// Reverse index: first custom domain route wins.
		if r.Host != "" {
			if _, exists := nv.customDomainRoutes[note.PathID]; !exists {
				nv.customDomainRoutes[note.PathID] = struct{ Host, Path string }{r.Host, path}
			}
		}
	}
}

// CustomDomains returns all non-empty hosts declared in RouteMap.
func (nv *NoteViews) CustomDomains() []string {
	var domains []string
	for host := range nv.RouteMap {
		if host != "" {
			domains = append(domains, host)
		}
	}
	return domains
}

// IsCustomDomain reports whether host is a known custom domain (has explicit routes in RouteMap).
func (nv *NoteViews) IsCustomDomain(host string) bool {
	if host == "" {
		return false
	}
	_, ok := nv.RouteMap[host]
	return ok
}

// countWordsForReadingTime counts words in a single pass, skipping code blocks.
// This is optimized for reading time calculation - exact accuracy is not required.
// No allocations, no regex - just a simple state machine.
func countWordsForReadingTime(content string) int {
	wordCount := 0
	inWord := false
	inCodeBlock := false
	backtickCount := 0

	for i := range len(content) {
		c := content[i]

		// Track code block fences (```)
		if c == '`' {
			backtickCount++
			if backtickCount == 3 {
				inCodeBlock = !inCodeBlock
				backtickCount = 0
			}
			inWord = false
			continue
		}
		backtickCount = 0

		// Skip content inside code blocks
		if inCodeBlock {
			continue
		}

		// Check if character is a word character (letter or digit)
		isWordChar := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c >= 0x80 // 0x80+ for UTF-8 multibyte

		if isWordChar {
			if !inWord {
				wordCount++
				inWord = true
			}
		} else {
			inWord = false
		}
	}

	return wordCount
}

// IsSystem returns true if any path component starts with "_".
// Such notes (e.g. _footer.md, _layouts/) are internal and hidden from listings and search.
func (n *NoteView) IsSystem() bool {
	p := filepath.ToSlash(n.Path)
	return len(p) > 0 && p[0] == '_' || strings.Contains(p, "/_")
}

// IsSiteChrome reports whether the note is site chrome — the _header/_footer
// notes the page template wraps every note in (see defaulttemplate.HeaderRef).
// Chrome renders for anonymous visitors regardless of its own `free` flag or
// subgraph gates — even the sign-in wall page is wrapped in it — so the markup
// it contributes, and the assets in it (e.g. the site logo), are public by
// construction. Matched by name in any folder, mirroring how chrome
// is resolved per language/section (docs/_header.md, docs/ru/_header.md).
// A note wired as chrome under some other name is not matched here; it has to
// carry free: true for its assets to be treated as public.
func (n *NoteView) IsSiteChrome() bool {
	if n == nil {
		return false
	}
	base := filepath.ToSlash(n.Path)
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSuffix(base, ".md")
	return base == "_header" || base == "_footer"
}

// IsAnonymouslyReadable reports whether the note's content may reach a
// requester with no session: a free note opens to everyone, whatever its
// subgraphs say, and .html files are never user content.
//
// System notes pass this gate. They are never served as their own page, but
// their rendered content ships inside public pages as chrome (_header,
// _footer) or transclusion, so the bytes behind them — assets included — are
// already anonymous-visible. Being *listed* by an unauthenticated endpoint is
// a stricter question; use IsPubliclyReadable for that.
func (n *NoteView) IsAnonymouslyReadable() bool {
	return n != nil && n.Free && !strings.HasSuffix(n.Path, ".html")
}

// IsUngatedPartial reports whether n is a system note (_name.md) without a
// subgraph gate: such notes are never served as pages, and exist to be
// embedded into others.
func (n *NoteView) IsUngatedPartial() bool {
	return n.IsSystem() && len(n.SubgraphNames) == 0 && !n.RequiresSignin() && !strings.HasSuffix(n.Path, ".html")
}

func (n *NoteView) RequiresSignin() bool {
	for _, subgraph := range n.Subgraphs {
		if subgraph != nil && subgraph.RequireSignin {
			return true
		}
	}
	return false
}

// IsPubliclyReadable reports whether a note may be exposed as an item through
// an unauthenticated endpoint. Such endpoints (RSS, template feeds) have no
// user context, so they must honor the same static gates as anonymous page
// rendering rather than relying on Free alone, plus two more: system notes and
// noindex notes are hidden from every listing.
func (n *NoteView) IsPubliclyReadable() bool {
	return n.IsAnonymouslyReadable() && !n.IsSystem() && !n.NoIndex
}
