package mdloader

import (
	"bytes"
	"html/template"
	"strings"
	"sync"
	"trip2g/internal/logger"
	"trip2g/internal/model"

	"go.abhg.dev/goldmark/wikilink"
)

type myLinkResolver struct {
	log logger.Logger

	nvs *model.NoteViews

	currentPage *model.NoteView

	// renderMu serializes request-time partial renders: they share this
	// resolver and the goldmark renderer with every other note of the load.
	renderMu sync.Mutex

	// embedRendering tracks notes during load: true while a note is being
	// rendered, false once its HTML is final. nil after load.
	embedRendering map[*model.NoteView]bool

	// renderingPreview is true while the free preview of a note is rendered:
	// anonymous readers see it, so it may embed only anonymously readable notes.
	renderingPreview bool

	// domainRenderNotes maps domain-specific paths to NoteViews during
	// domain re-render. Used by linkRenderer to find notes for data-pid
	// and paywall classes when the href is a domain path (not a permalink).
	// nil during normal rendering.
	domainRenderNotes map[string]*model.NoteView

	// chartData supplies cached rows for url/internal datachart sources; nil if
	// the host app didn't wire a provider.
	chartData ChartDataProvider

	// probes collects what the note being rendered learns from other notes;
	// nil outside a load render. See BuildCache.
	probes *[]renderProbe
}

func (r *myLinkResolver) record(probe renderProbe) {
	if r == nil || r.probes == nil {
		return
	}
	*r.probes = append(*r.probes, probe)
}

// answer asks again what probe asked, against the current load.
func (r *myLinkResolver) answer(probe renderProbe) (string, template.HTML) {
	r.renderingPreview = probe.preview
	defer func() { r.renderingPreview = false }()

	switch probe.kind {
	case probeAnchor:
		fragment, _ := resolveHeadingAnchor(r.nvs, r.currentPage, probe.link)
		return fragment, ""
	case probeLinkAttrs:
		return linkAttributes(r.nvs, r, probe.link, probe.dest), ""
	case probeEmbed:
		plan := planEmbed(r.nvs, r, probe.dest)
		return plan.result(), plan.html()
	}
	return "", ""
}

const _html = ".html"
const _hash = "#"

func (r *myLinkResolver) ResolveWikilink(n *wikilink.Node) ([]byte, error) {
	// Strip trailing backslash: inside GFM table cells, Obsidian escapes the
	// pipe as \| and the wikilink parser leaves the \ in the target.
	rawTarget := bytes.TrimSuffix(n.Target, []byte(`\`))

	assetReplace, ok := r.currentPage.AssetReplaces[string(rawTarget)]
	if ok && assetReplace != nil {
		return []byte(assetReplace.URL), nil
	}

	// Check if this link was resolved in extractInLinks
	// This allows us to avoid mutating the AST, which breaks caching
	target := rawTarget
	if resolved, found := r.currentPage.ResolvedLinks[string(rawTarget)]; found {
		target = []byte(resolved)
	}

	// Remove .html extension if present in the target
	if bytes.HasSuffix(target, []byte(_html)) {
		target = target[:len(target)-len(_html)]
	}

	fragment, _ := resolveHeadingAnchor(r.nvs, r.currentPage, n)
	r.record(renderProbe{kind: probeAnchor, link: n, preview: r.renderingPreview, result: fragment})

	dest := make([]byte, len(target)+len(_hash)+len(fragment))
	var i int
	if len(target) > 0 {
		i += copy(dest, target)
	}
	if len(fragment) > 0 {
		i += copy(dest[i:], _hash)
		i += copy(dest[i:], fragment)
	}

	return dest[:i], nil
}

// resolveHeadingAnchor turns a wikilink's heading fragment into the id of
// that heading in the target note (the source note for [[#...]]), dropping the
// backslash a table cell leaves before an escaped alias pipe. ok is false when
// the target note exists but has no such heading. Block refs (#^id) and
// fragments of links that resolve to no note are returned as written.
func resolveHeadingAnchor(nvs *model.NoteViews, source *model.NoteView, n *wikilink.Node) (string, bool) {
	fragment := strings.TrimSuffix(string(n.Fragment), `\`)
	if fragment == "" || strings.HasPrefix(fragment, "^") {
		return fragment, true
	}

	note := source
	target := strings.TrimSuffix(string(n.Target), `\`)
	if target != "" {
		note = nvs.ResolveWikilinkTarget(source, target)
	}
	if note == nil {
		return fragment, true
	}

	id, found := note.HeadingAnchor(fragment)
	if !found {
		return fragment, false
	}

	return id, true
}
