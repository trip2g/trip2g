package mdloader_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"unsafe"

	"trip2g/internal/logger"
	"trip2g/internal/mdloader"
	"trip2g/internal/model"

	"github.com/stretchr/testify/require"
)

// vault is an ordered set of notes with stable path ids: a path keeps its id
// while it exists, a new path gets a new one.
type vault struct {
	paths   []string
	content map[string]string
	assets  map[string]map[string]*model.NoteAssetReplace
	ids     map[string]int64
	nextID  int64
}

func newVault() *vault {
	return &vault{
		content: map[string]string{},
		assets:  map[string]map[string]*model.NoteAssetReplace{},
		ids:     map[string]int64{},
	}
}

func (v *vault) put(path, content string) {
	if _, ok := v.content[path]; !ok {
		v.paths = append(v.paths, path)
		v.nextID++
		v.ids[path] = v.nextID
	}
	v.content[path] = content
}

func (v *vault) remove(path string) {
	delete(v.content, path)
	delete(v.ids, path)
	delete(v.assets, path)
	v.paths = slices.DeleteFunc(v.paths, func(p string) bool { return p == path })
}

func (v *vault) rename(from, to string) {
	content := v.content[from]
	v.remove(from)
	v.put(to, content)
}

func (v *vault) sources() []mdloader.SourceFile {
	srcs := make([]mdloader.SourceFile, 0, len(v.paths))
	for _, path := range v.paths {
		srcs = append(srcs, mdloader.SourceFile{
			Path:      path,
			PathID:    v.ids[path],
			VersionID: v.ids[path] * 100,
			Content:   []byte(v.content[path]),
			Assets:    v.assets[path],
		})
	}
	return srcs
}

// incrementalLoader reloads the way noteloader does: unchanged notes come back
// through NoteCache, and one BuildCache lives across loads.
type incrementalLoader struct {
	cache *mdloader.BuildCache
	prev  *model.NoteViews
}

func (il *incrementalLoader) load(t testing.TB, options mdloader.Options) *model.NoteViews {
	t.Helper()
	if il.cache == nil {
		il.cache = mdloader.NewBuildCache()
	}
	prev := il.prev
	options.BuildCache = il.cache
	options.NoteCache = func(src mdloader.SourceFile) *model.NoteView {
		if prev == nil {
			return nil
		}
		old, ok := prev.PathMap[src.Path]
		if ok && bytes.Equal(old.Content, src.Content) {
			return old
		}
		return nil
	}
	nvs, err := mdloader.Load(options)
	require.NoError(t, err)
	il.prev = nvs
	return nvs
}

func fullLoad(t testing.TB, options mdloader.Options) *model.NoteViews {
	t.Helper()
	nvs, err := mdloader.Load(options)
	require.NoError(t, err)
	return nvs
}

func notePath(n *model.NoteView) string {
	if n == nil {
		return ""
	}
	return n.Path
}

// noteFacts flattens every exported field of a note, with references to other
// notes replaced by their paths, plus the HTML it serves on each host.
func noteFacts(n *model.NoteView, hosts []string) map[string]any {
	facts := map[string]any{}
	v := reflect.ValueOf(n).Elem()
	for i := range v.NumField() {
		field := v.Type().Field(i)
		// HeadingCount is scratch state of heading id generation, which marks
		// the ids on the AST: a note parsed once and reloaded already has them.
		if !field.IsExported() || field.Name == "PartialRenderer" || field.Name == "HeadingCount" {
			continue
		}
		facts[field.Name] = v.Field(i).Interface()
	}

	subgraphs := map[string][3]string{}
	for name, sg := range n.Subgraphs {
		subgraphs[name] = [3]string{notePath(sg.Home), notePath(sg.Sidebar), strconvBool(sg.RequireSignin)}
	}
	facts["Subgraphs"] = subgraphs

	var redirects []string
	for _, lr := range n.LangRedirects {
		redirects = append(redirects, lr.Lang+" "+lr.URL+" "+notePath(lr.Note))
	}
	facts["LangRedirects"] = redirects

	group := []string{}
	if n.LangGroup != nil {
		group = append(group, notePath(n.LangGroup.Hub))
		for _, lr := range n.LangGroup.Versions {
			group = append(group, lr.Lang+" "+notePath(lr.Note))
		}
	}
	facts["LangGroup"] = group

	alternatives := map[string]string{}
	for lang, note := range n.LangAlternatives {
		alternatives[lang] = notePath(note)
	}
	facts["LangAlternatives"] = alternatives

	for _, host := range hosts {
		facts["HTMLForHost "+host] = string(n.HTMLForHost(host))
	}

	return facts
}

func strconvBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func pathsOf(notes []*model.NoteView) []string {
	paths := make([]string, len(notes))
	for i, n := range notes {
		paths[i] = notePath(n)
	}
	return paths
}

func indexFacts(nvs *model.NoteViews) map[string]any {
	byURL := func(m map[string]*model.NoteView) map[string]string {
		res := make(map[string]string, len(m))
		for k, n := range m {
			res[k] = notePath(n)
		}
		return res
	}
	byName := func(m map[string][]*model.NoteView) map[string][]string {
		res := make(map[string][]string, len(m))
		for k, notes := range m {
			res[k] = pathsOf(notes)
		}
		return res
	}

	routes := map[string]map[string]string{}
	for host, m := range nvs.RouteMap {
		routes[host] = byURL(m)
	}

	subgraphs := map[string][3]string{}
	for name, sg := range nvs.Subgraphs {
		subgraphs[name] = [3]string{notePath(sg.Home), notePath(sg.Sidebar), strconvBool(sg.RequireSignin)}
	}

	var federation []string
	for _, f := range nvs.MCPFederationNotes {
		federation = append(federation, notePath(f.Note)+" "+f.URL+" "+f.ID+" "+f.Path)
	}
	sort.Strings(federation)

	sections := slices.Clone(nvs.LayoutSections)
	sort.Slice(sections, func(i, j int) bool {
		return sections[i].NotePath+sections[i].Section < sections[j].NotePath+sections[j].Section
	})

	domains := nvs.CustomDomains()
	sort.Strings(domains)

	return map[string]any{
		"Map":                byURL(nvs.Map),
		"PathMap":            byURL(nvs.PathMap),
		"List":               pathsOf(nvs.List),
		"BasenameMap":        byName(nvs.BasenameMap),
		"NameMap":            byName(nvs.NameMap),
		"Subgraphs":          subgraphs,
		"RouteMap":           routes,
		"MCPFederationNotes": federation,
		"LayoutSections":     sections,
		"CustomDomains":      domains,
		"Version":            nvs.Version,
		"WikilinkResolution": nvs.WikilinkResolution,
	}
}

func hostsOf(nvs *model.NoteViews) []string {
	hosts := append([]string{""}, nvs.CustomDomains()...)
	sort.Strings(hosts)
	return hosts
}

func requireSameBuild(t *testing.T, step string, want, got *model.NoteViews) {
	t.Helper()
	require.Equal(t, indexFacts(want), indexFacts(got), "%s: indexes", step)

	hosts := hostsOf(want)
	for path, wantNote := range want.PathMap {
		gotNote := got.PathMap[path]
		require.NotNil(t, gotNote, "%s: %s is missing", step, path)
		wantFacts := noteFacts(wantNote, hosts)
		gotFacts := noteFacts(gotNote, hosts)
		for name, value := range wantFacts {
			require.Equal(t, value, gotFacts[name], "%s: %s.%s", step, path, name)
		}
	}
}

func htmlData(n *model.NoteView) *byte {
	return unsafe.StringData(string(n.HTML))
}

type chartRows struct {
	rows string
}

func (c *chartRows) ChartRows(_ int64, _ model.NoteViewChart) model.ChartRowsResult {
	return model.ChartRowsResult{Rows: []byte(c.rows)}
}

func fixtureVault() *vault {
	v := newVault()
	v.put("a.md", "---\nfree: true\n---\n# A\n\nSee [[b]], [[b#Second]], [[c|the c note]] and [[ghost]].\n\n![[_part]]\n\n![[d]]\n\n![[pic.png]]\n")
	v.put("b.md", "---\nfree: true\nsubgraph: sg1\n---\n# B\n\n## First\n\ntext\n\n## Second\n\nmore text, back to [[a]]\n")
	v.put("c.md", "---\nsubgraph: sg2\n---\n# C\n\nPaid text. [[b#First]]\n")
	v.put("d.md", "---\nfree: true\n---\n# D\n\nD embeds e:\n\n![[e]]\n")
	v.put("e.md", "---\nfree: true\n---\n# E\n\nE body with [[a]].\n")
	v.put("_part.md", "Shared partial linking [[b]].\n")
	v.put("cyc1.md", "---\nfree: true\n---\n# Cyc1\n\n![[cyc2]]\n")
	v.put("cyc2.md", "---\nfree: true\n---\n# Cyc2\n\n![[cyc1]]\n")
	v.put("folder/x.md", "---\nfree: true\n---\n# X in folder\n")
	v.put("other/x.md", "---\nfree: true\n---\n# X in other\n")
	v.put("folder/y.md", "---\nfree: true\n---\n# Y\n\n[[x]] and [[x#Missing]]\n")
	v.put("preview.md", "---\nfree_paragraphs: 2\n---\n# Preview\n\nFirst paragraph.\n\n![[c]]\n\nThird paragraph after [[c]].\n")
	v.put("en/guide.md", "---\nfree: true\nlang: en\nlang_redirect:\n  - \"[[ru/guide]]\"\n---\n# Guide\n\n[[ru/guide]]\n")
	v.put("ru/guide.md", "---\nfree: true\nlang: ru\n---\n# Гайд\n\n[[en/guide]]\n")
	v.put("site/home.md", "---\nfree: true\nroute: site.test/\n---\n# Site\n\n[[a]] and [[landing]]\n")
	v.put("landing.md", "---\nfree: true\nroute: site.test/landing\n---\n# Landing\n\n[[site/home]] and [[b]]\n")
	v.put("_sidebar_sg1.md", "Sidebar: [[b]]\n")
	v.put("_rules.md", "---\ntype: frontmatter-patch\ninclude:\n  - folder/*\n---\n\n```jsonnet\n{ description: \"from the rules\" }\n```\n")
	v.put("chart.md", "---\nfree: true\n---\n# Chart\n\n```datachart\n"+
		`{"config": {"type": "bar"}, "data": {"source": "inline", "rows": [{"x": 1}]}}`+"\n```\n")
	v.put("fetched.md", "---\nfree: true\n---\n# Fetched\n\n```datachart\n"+
		`{"config": {"type": "bar"}, "data": {"source": "url", "url": "https://data.test/rows"}}`+"\n```\n")
	v.put("unrelated.md", "---\nfree: true\n---\n# Unrelated\n\nNothing links here, and it links nowhere.\n")
	v.put("board.canvas", `{"nodes":[],"edges":[]}`)
	v.assets["a.md"] = map[string]*model.NoteAssetReplace{
		"pic.png": {ID: 1, URL: "/_system/assets/h1/pic.png", Hash: "h1", FileName: "pic.png"},
	}
	return v
}

// TestBuildCacheMatchesFullBuild applies a sequence of edits, renames and
// deletes to a vault, and after each one compares the incremental build with a
// build from scratch: every note's metadata, HTML on every host, and the
// indexes must be the same.
func TestBuildCacheMatchesFullBuild(t *testing.T) {
	v := fixtureVault()
	charts := &chartRows{rows: `[{"x":1}]`}
	options := func() mdloader.Options {
		return mdloader.Options{
			Sources:                v.sources(),
			ChartData:              charts,
			Log:                    &logger.TestLogger{},
			PublicURL:              "https://main.test",
			Config:                 mdloader.Config{FreeParagraphs: 1},
			RequireSigninSubgraphs: map[string]bool{"sg2": false},
		}
	}

	steps := []struct {
		name   string
		change func()
	}{
		{"first load", func() {}},
		{"nothing changed", func() {}},
		{"heading in a linked note gets its own id", func() {
			v.put("b.md", strings.Replace(v.content["b.md"], "## Second", "## Second {#sec}", 1))
		}},
		{"heading renamed in a linked note", func() {
			v.put("b.md", strings.Replace(v.content["b.md"], "## Second", "## Second renamed", 1))
		}},
		{"transitively embedded note edited", func() {
			v.put("e.md", "---\nfree: true\n---\n# E\n\nE body changed, still linking [[a]].\n")
		}},
		{"linked note becomes free", func() {
			v.put("c.md", "---\nfree: true\nsubgraph: sg2\n---\n# C\n\nPaid text. [[b#First]]\n")
		}},
		{"missing note added", func() {
			v.put("ghost.md", "---\nfree: true\n---\n# Ghost\n")
		}},
		{"linked note renamed into another folder", func() {
			v.rename("b.md", "moved/b.md")
		}},
		{"note with the same basename added closer", func() {
			v.put("folder/b.md", "---\nfree: true\n---\n# B in folder\n\n## Second\n")
		}},
		{"embedded partial deleted", func() {
			v.remove("_part.md")
		}},
		{"embed cycle edited", func() {
			v.put("cyc1.md", "---\nfree: true\n---\n# Cyc1 edited\n\n![[cyc2]]\n")
		}},
		{"embedded note in a free preview becomes paid", func() {
			v.put("c.md", "---\nsubgraph: sg2\n---\n# C\n\nPaid again.\n")
		}},
		{"lang version edited", func() {
			v.put("ru/guide.md", "---\nfree: true\nlang: ru\n---\n# Гайд, новый\n\n[[en/guide]]\n")
		}},
		{"route moved to another host", func() {
			v.put("landing.md", "---\nfree: true\nroute: other.test/landing\n---\n# Landing\n\n[[site/home]] and [[b]]\n")
		}},
		{"asset replaced with the same note text", func() {
			v.assets["a.md"] = map[string]*model.NoteAssetReplace{
				"pic.png": {ID: 2, URL: "/_system/assets/h2/pic.png", Hash: "h2", FileName: "pic.png"},
			}
		}},
		{"fetched chart rows changed", func() {
			charts.rows = `[{"x":2}]`
		}},
		{"vault patch edited", func() {
			v.put("_rules.md", strings.Replace(v.content["_rules.md"], "from the rules", "from the new rules", 1))
		}},
		{"embedding note deleted", func() {
			v.remove("d.md")
		}},
		{"sidebar deleted", func() {
			v.remove("_sidebar_sg1.md")
		}},
	}

	var il incrementalLoader
	for _, step := range steps {
		step.change()
		got := il.load(t, options())
		want := fullLoad(t, options())
		requireSameBuild(t, step.name, want, got)
	}
}

// TestBuildCacheReusesUnreachedNotes pins that the cache does its job: a note
// no change reaches keeps the previous load's HTML, and a note that embeds or
// links to the changed note gets new HTML.
func TestBuildCacheReusesUnreachedNotes(t *testing.T) {
	v := fixtureVault()
	options := func() mdloader.Options {
		return mdloader.Options{Sources: v.sources(), Log: &logger.TestLogger{}, PublicURL: "https://main.test"}
	}

	var il incrementalLoader
	first := il.load(t, options())

	v.put("e.md", "---\nfree: true\n---\n# E\n\nE body changed.\n")
	second := il.load(t, options())

	require.Same(t, htmlData(first.PathMap["unrelated.md"]), htmlData(second.PathMap["unrelated.md"]))
	require.Same(t, htmlData(first.PathMap["c.md"]), htmlData(second.PathMap["c.md"]))
	require.NotEqual(t, first.PathMap["d.md"].HTML, second.PathMap["d.md"].HTML, "d embeds e")
	require.NotEqual(t, first.PathMap["a.md"].HTML, second.PathMap["a.md"].HTML, "a embeds d")
}

// TestBuildCacheLeavesPreviousSnapshotAlone pins that a reload writes nothing
// into the notes of the snapshot before it, which readers may still hold.
func TestBuildCacheLeavesPreviousSnapshotAlone(t *testing.T) {
	v := fixtureVault()
	options := func() mdloader.Options {
		return mdloader.Options{Sources: v.sources(), Log: &logger.TestLogger{}, PublicURL: "https://main.test"}
	}

	var il incrementalLoader
	first := il.load(t, options())
	hosts := hostsOf(first)
	before := map[string]map[string]any{}
	for path, n := range first.PathMap {
		before[path] = noteFacts(n, hosts)
	}

	v.put("b.md", strings.Replace(v.content["b.md"], "## Second", "## Second renamed", 1))
	v.put("ghost.md", "---\nfree: true\n---\n# Ghost\n\n[[a]]\n")
	il.load(t, options())

	for path, n := range first.PathMap {
		require.Equal(t, before[path], noteFacts(n, hosts), path)
	}
}

// TestBuildCacheMatchesFullBuildOnDocs runs the comparison on this
// repository's own docs vault.
func TestBuildCacheMatchesFullBuildOnDocs(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the docs vault several times")
	}

	v := newVault()
	root := filepath.Join("..", "..", "docs")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, _ := filepath.Rel(root, path)
		v.put(filepath.ToSlash(rel), string(content))
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, len(v.paths), 100)

	options := func() mdloader.Options {
		return mdloader.Options{Sources: v.sources(), Log: &logger.DummyLogger{}, PublicURL: "https://main.test"}
	}

	mostLinked := func() string {
		nvs := fullLoad(t, options())
		best, bestCount := "", -1
		for _, path := range v.paths {
			n := nvs.PathMap[path]
			if len(n.InLinks) > bestCount || (len(n.InLinks) == bestCount && path < best) {
				best, bestCount = path, len(n.InLinks)
			}
		}
		return best
	}()
	embedded := ""
	for _, path := range v.paths {
		if strings.Contains(v.content[path], "![[") {
			embedded = path
			break
		}
	}
	require.NotEmpty(t, embedded)

	steps := []struct {
		name   string
		change func()
	}{
		{"first load", func() {}},
		{"most linked note edited", func() {
			v.put(mostLinked, v.content[mostLinked]+"\n\n## A new section\n\nnew text\n")
		}},
		{"note with embeds edited", func() {
			v.put(embedded, v.content[embedded]+"\n\nan appended line\n")
		}},
		{"most linked note renamed", func() {
			v.rename(mostLinked, "renamed/"+filepath.Base(mostLinked))
		}},
		{"note deleted", func() {
			v.remove(v.paths[len(v.paths)/2])
		}},
	}

	var il incrementalLoader
	for _, step := range steps {
		step.change()
		got := il.load(t, options())
		want := fullLoad(t, options())
		requireSameBuild(t, step.name, want, got)
	}
}
