package markdownv2_test

import (
	"os"
	"strings"
	"testing"
	"time"
	"trip2g/internal/logger"
	"trip2g/internal/markdownv2"
	"trip2g/internal/mdloader"

	"github.com/stretchr/testify/require"
)

func TestHTMLContent(t *testing.T) {
	obsidianMarkdown, err := os.ReadFile("obsidian.md")
	require.NoError(t, err)

	telegramHTML, err := os.ReadFile("telegram.html")
	require.NoError(t, err)

	mdOptions := mdloader.Options{
		Sources: []mdloader.SourceFile{{
			Content: []byte(`---
free: true
title: "Sample Note"
---
` + string(obsidianMarkdown)),
		}},
		Log:     &logger.TestLogger{},
		Version: "latest",
	}

	nvs, err := mdloader.Load(mdOptions)
	require.NoError(t, err)

	nvs.List[0].Ast().Dump(nvs.List[0].Content, 2)

	convertor := markdownv2.HTMLConverter{}

	res := convertor.Process(nvs.List[0])

	require.Empty(t, res.Warnings)
	require.Equal(t, strings.Trim(string(telegramHTML), "\n"), res.Content)
}

func TestHTMLContentEmoji(t *testing.T) {
	obsidianMarkdown, err := os.ReadFile("obsidian_emoji.md")
	require.NoError(t, err)

	telegramHTML, err := os.ReadFile("telegram_emoji.html")
	require.NoError(t, err)

	mdOptions := mdloader.Options{
		Sources: []mdloader.SourceFile{{
			Content: []byte(`---
free: true
title: "Sample Note"
---
` + string(obsidianMarkdown)),
		}},
		Log:     &logger.TestLogger{},
		Version: "latest",
	}

	nvs, err := mdloader.Load(mdOptions)
	require.NoError(t, err)

	nvs.List[0].Ast().Dump(nvs.List[0].Content, 2)

	convertor := markdownv2.HTMLConverter{}

	res := convertor.Process(nvs.List[0])

	require.Empty(t, res.Warnings)
	require.Equal(t, strings.Trim(string(telegramHTML), "\n"), res.Content)
}

func TestHTMLNewLines(t *testing.T) {
	mdOptions := mdloader.Options{
		Sources: []mdloader.SourceFile{{
			Content: []byte(`---
free: true
title: "Sample Note"
---
**Hello World**

A first paragraph.

A second paragraph
with 2 new lines above.

A third paragraph.`),
		}},
		Log:     &logger.TestLogger{},
		Version: "latest",
	}

	nvs, err := mdloader.Load(mdOptions)
	require.NoError(t, err)

	convertor := markdownv2.HTMLConverter{}

	res := convertor.Process(nvs.List[0])

	expectedHTML := `<b>Hello World</b>

A first paragraph.

A second paragraph
with 2 new lines above.

A third paragraph.`

	require.Empty(t, res.Warnings)
	require.Equal(t, expectedHTML, res.Content)
}

func TestHTMLRegularLinks(t *testing.T) {
	tests := []struct {
		name     string
		markdown string
		expected string
	}{
		{
			name:     "simple link",
			markdown: "Check [this link](https://example.com) here",
			expected: `Check <a href="https://example.com">this link</a> here`,
		},
		{
			name:     "link with special chars",
			markdown: "See [docs](https://example.com/path?foo=bar&baz=qux)",
			expected: `See <a href="https://example.com/path?foo=bar&amp;baz=qux">docs</a>`,
		},
		{
			name:     "link in bold text",
			markdown: "**Bold [link](https://example.com) text**",
			expected: `<b>Bold <a href="https://example.com">link</a> text</b>`,
		},
		{
			name:     "multiple links",
			markdown: "[First](https://one.com) and [Second](https://two.com)",
			expected: `<a href="https://one.com">First</a> and <a href="https://two.com">Second</a>`,
		},
		{
			name:     "autolink (bare URL)",
			markdown: "Watch https://www.youtube.com/watch?v=0S8DY7k_7Yw here",
			expected: `Watch <a href="https://www.youtube.com/watch?v=0S8DY7k_7Yw">https://www.youtube.com/watch?v=0S8DY7k_7Yw</a> here`,
		},
		{
			name:     "autolink youtube",
			markdown: "https://www.youtube.com/watch?v=abc123",
			expected: `<a href="https://www.youtube.com/watch?v=abc123">https://www.youtube.com/watch?v=abc123</a>`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			res := convertor.Process(nvs.List[0])

			require.Empty(t, res.Warnings)
			require.Equal(t, tt.expected, res.Content)
		})
	}
}

func TestHTMLList(t *testing.T) {
	tests := []struct {
		name     string
		markdown string
		expected string
	}{
		{
			name: "simple unordered list",
			markdown: `- first item
- second item
- third item`,
			expected: `- first item
- second item
- third item`,
		},
		{
			name: "simple ordered list",
			markdown: `1. first item
2. second item
3. third item`,
			expected: `1. first item
2. second item
3. third item`,
		},
		{
			name: "ordered list starting from 3",
			markdown: `3. third item
4. fourth item`,
			expected: `3. third item
4. fourth item`,
		},
		{
			name: "paragraph followed by unordered list",
			markdown: `Unordered list:
- First item
- Second item
- Third item`,
			expected: `Unordered list:
- First item
- Second item
- Third item`,
		},
		{
			name: "paragraph followed by ordered list",
			markdown: `Numbered list:
1. First step
2. Second step
3. Third step`,
			expected: `Numbered list:
1. First step
2. Second step
3. Third step`,
		},
		{
			name: "multiple paragraphs with lists",
			markdown: `Unordered list:
- First item
- Second item
- Third item

Numbered list:
1. First step
2. Second step
3. Third step`,
			expected: `Unordered list:
- First item
- Second item
- Third item

Numbered list:
1. First step
2. Second step
3. Third step`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			res := convertor.Process(nvs.List[0])

			require.Empty(t, res.Warnings)
			require.Equal(t, tt.expected, res.Content)
		})
	}
}

// Block-level elements inside a blockquote must stay inside it
// (regression: they used to leak out of the <blockquote> tag).
func TestHTMLBlockquoteNestedBlocks(t *testing.T) {
	tests := []struct {
		name     string
		markdown string
		expected string
	}{
		{
			name:     "multiple paragraphs in blockquote",
			markdown: "> first para\n>\n> second para",
			expected: "<blockquote>first para\n\nsecond para</blockquote>",
		},
		{
			name:     "code block in blockquote",
			markdown: "> quote with code\n> ```\n> x\n> ```",
			expected: "<blockquote>quote with code\n<pre>x</pre></blockquote>",
		},
		{
			name:     "list in blockquote",
			markdown: "> a list:\n> - one\n> - two",
			expected: "<blockquote>a list:\n- one\n- two</blockquote>",
		},
		{
			name:     "nested blockquote stays inside outer",
			markdown: "before\n\n> outer\n> > inner",
			expected: "before\n\n<blockquote>outer<blockquote>inner</blockquote></blockquote>",
		},
		{
			name:     "paragraph then blockquote keeps blank line separator",
			markdown: "before\n\n> quoted",
			expected: "before\n\n<blockquote>quoted</blockquote>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			res := convertor.Process(nvs.List[0])

			require.Empty(t, res.Warnings)
			require.Equal(t, tt.expected, res.Content)
		})
	}
}

// A blockquote ending with || is a Telegram expandable quote. Callouts share the
// same emit path, so this pins the existing behaviour.
func TestHTMLBlockquoteExpandable(t *testing.T) {
	tests := []struct {
		name     string
		markdown string
		expected string
	}{
		{
			name:     "multiline quote ending with ||",
			markdown: "> spoiler quote\n> hidden||",
			expected: "<blockquote expandable>spoiler quote\nhidden</blockquote>",
		},
		{
			name:     "single line quote ending with ||",
			markdown: "> hidden||",
			expected: "<blockquote expandable>hidden</blockquote>",
		},
		{
			name:     "quote without || stays plain",
			markdown: "> visible",
			expected: "<blockquote>visible</blockquote>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			res := convertor.Process(nvs.List[0])

			require.Empty(t, res.Warnings)
			require.Equal(t, tt.expected, res.Content)
		})
	}
}

// Obsidian callouts become Telegram blockquotes with a bold title line.
// The fold marker decides expandability: `-` (collapsed) -> <blockquote expandable>,
// `+` and no marker -> plain <blockquote>.
// Regression: callouts used to be dropped entirely, body included, with an
// "unexpected markdown node: Callout" warning — hence require.Empty on warnings.
func TestHTMLCallout(t *testing.T) {
	tests := []struct {
		name     string
		markdown string
		expected string
	}{
		{
			name:     "callout with custom title",
			markdown: "> [!note] My Title\n> body line",
			expected: "<blockquote><b>My Title</b>\nbody line</blockquote>",
		},
		{
			name:     "non-ascii type capitalizes by rune, not byte",
			markdown: "> [!заметка]\n> body line",
			expected: "<blockquote><b>Заметка</b>\nbody line</blockquote>",
		},
		{
			name:     "callout without title falls back to capitalized type",
			markdown: "> [!warning]\n> body line",
			expected: "<blockquote><b>Warning</b>\nbody line</blockquote>",
		},
		{
			name:     "collapsed callout is expandable",
			markdown: "> [!tip]- Collapsed\n> hidden body",
			expected: "<blockquote expandable><b>Collapsed</b>\nhidden body</blockquote>",
		},
		{
			name:     "collapsed callout without title",
			markdown: "> [!warning]-\n> hidden body",
			expected: "<blockquote expandable><b>Warning</b>\nhidden body</blockquote>",
		},
		{
			name:     "expanded callout is a plain quote",
			markdown: "> [!tip]+ Expanded\n> shown body",
			expected: "<blockquote><b>Expanded</b>\nshown body</blockquote>",
		},
		{
			name:     "uppercase type keeps the title verbatim",
			markdown: "> [!NOTE] Upper\n> b",
			expected: "<blockquote><b>Upper</b>\nb</blockquote>",
		},
		{
			name:     "inline formatting in body survives",
			markdown: "> [!note] Inline\n> some **bold**, a [link](https://example.com) and `code`",
			expected: "<blockquote><b>Inline</b>\nsome <b>bold</b>, a <a href=\"https://example.com\">link</a> and <code>code</code></blockquote>",
		},
		{
			name:     "multiple paragraphs in body",
			markdown: "> [!note] T\n> p1\n>\n> p2",
			expected: "<blockquote><b>T</b>\np1\n\np2</blockquote>",
		},
		{
			name:     "list in body",
			markdown: "> [!note] T\n> steps:\n> - one\n> - two",
			expected: "<blockquote><b>T</b>\nsteps:\n- one\n- two</blockquote>",
		},
		{
			name:     "code block in body",
			markdown: "> [!note] T\n> ```\n> x\n> ```",
			expected: "<blockquote><b>T</b>\n<pre>x</pre></blockquote>",
		},
		{
			name:     "nested blockquote in body",
			markdown: "> [!note] T\n> > inner",
			expected: "<blockquote><b>T</b>\n<blockquote>inner</blockquote></blockquote>",
		},
		{
			name:     "callout between paragraphs",
			markdown: "before\n\n> [!note] T\n> body\n\nafter",
			expected: "before\n\n<blockquote><b>T</b>\nbody</blockquote>\n\nafter",
		},
		{
			name:     "callout right after a paragraph keeps a blank line separator",
			markdown: "before\n> [!note] T\n> body",
			expected: "before\n\n<blockquote><b>T</b>\nbody</blockquote>",
		},
		{
			name:     "empty callout renders the title only",
			markdown: "> [!note]",
			expected: "<blockquote><b>Note</b></blockquote>",
		},
		{
			name:     "unknown type with title",
			markdown: "> [!gallery] Photo Wall\n> body",
			expected: "<blockquote><b>Photo Wall</b>\nbody</blockquote>",
		},
		{
			name:     "unknown type without title",
			markdown: "> [!gallery]\n> body",
			expected: "<blockquote><b>Gallery</b>\nbody</blockquote>",
		},
		{
			name:     "title is html-escaped",
			markdown: "> [!note] Title with <b>&</b>\n> body",
			expected: "<blockquote><b>Title with &lt;b&gt;&amp;&lt;/b&gt;</b>\nbody</blockquote>",
		},
		{
			name:     "plain blockquote is not a callout",
			markdown: "> plain quote\n> not a callout",
			expected: "<blockquote>plain quote\nnot a callout</blockquote>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			res := convertor.Process(nvs.List[0])

			require.Empty(t, res.Warnings, "callout must not warn as an unexpected node")
			require.Equal(t, tt.expected, res.Content)
		})
	}
}

func TestHTMLWikilinks(t *testing.T) {
	tests := []struct {
		name         string
		markdown     string
		linkResolver markdownv2.LinkResolver
		expected     string
		warnings     int
	}{
		{
			name:     "wikilink with resolver",
			markdown: "See [[internal-note]] for details",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				if target == "internal-note" {
					return &markdownv2.LinkResolverResult{
						URL:   "https://example.com/notes/internal-note",
						Label: "internal-note",
					}, nil
				}
				return nil, nil
			},
			expected: `See <a href="https://example.com/notes/internal-note">internal-note</a> for details`,
			warnings: 0,
		},
		{
			name:     "wikilink with fragment (custom text)",
			markdown: "See [[internal-note|Custom Text]] here",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				return &markdownv2.LinkResolverResult{
					URL:   "https://example.com/notes/" + target,
					Label: "Custom Text",
				}, nil
			},
			expected: `See <a href="https://example.com/notes/internal-note">Custom Text</a> here`,
			warnings: 0,
		},
		{
			name:     "resolver returns nil result (regression: used to panic)",
			markdown: "See [[unknown]] here",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				return nil, nil
			},
			expected: `See  here`,
			warnings: 0,
		},
		{
			name:     "wikilink with resolver error",
			markdown: "See [[missing-note]] here",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				return nil, &markdownv2.LinkResolverError{Target: target, Reason: "not found"}
			},
			expected: `See  here`,
			warnings: 1,
		},
		{
			name:     "multiple wikilinks",
			markdown: "Read [[first]] and [[second]]",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				return &markdownv2.LinkResolverResult{
					URL:   "https://example.com/" + target,
					Label: target,
				}, nil
			},
			expected: `Read <a href="https://example.com/first">first</a> and <a href="https://example.com/second">second</a>`,
			warnings: 0,
		},
		{
			name:     "wikilink in blockquote",
			markdown: "> Check [[note]] here",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				return &markdownv2.LinkResolverResult{
					URL:   "https://example.com/" + target,
					Label: target,
				}, nil
			},
			expected: `<blockquote>Check <a href="https://example.com/note">note</a> here</blockquote>`,
			warnings: 0,
		},
		{
			name:     "wikilink with fragment in blockquote",
			markdown: "> Read [[first|Fragment Text]] here",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				return &markdownv2.LinkResolverResult{
					URL:   "https://example.com/" + target,
					Label: "Fragment Text",
				}, nil
			},
			expected: `<blockquote>Read <a href="https://example.com/first">Fragment Text</a> here</blockquote>`,
			warnings: 0,
		},
		{
			name:     "unpublished link with PublishAt",
			markdown: "See [[future-note]] for details",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				publishAt := time.Date(2025, 11, 5, 14, 30, 0, 0, time.UTC)
				return &markdownv2.LinkResolverResult{
					URL:       "",
					Label:     "future-note",
					PublishAt: &publishAt,
				}, nil
			},
			expected: "See <u>future-note</u> for details\n\n—————————\n🔜 Скоро выйдут:\n• <u>future-note</u> — 5 ноября, 14:30\n\n📬 Подпишитесь, чтобы не пропустить",
			warnings: 0,
		},
		{
			name:     "multiple unpublished links",
			markdown: "Read [[first-post]] and [[second-post]]",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				var publishAt time.Time
				if target == "first-post" {
					publishAt = time.Date(2025, 11, 5, 14, 30, 0, 0, time.UTC)
				} else {
					publishAt = time.Date(2025, 11, 7, 10, 0, 0, 0, time.UTC)
				}
				return &markdownv2.LinkResolverResult{
					URL:       "",
					Label:     target,
					PublishAt: &publishAt,
				}, nil
			},
			expected: "Read <u>first-post</u> and <u>second-post</u>\n\n—————————\n🔜 Скоро выйдут:\n• <u>first-post</u> — 5 ноября, 14:30\n• <u>second-post</u> — 7 ноября, 10:00\n\n📬 Подпишитесь, чтобы не пропустить",
			warnings: 0,
		},
		{
			name:     "mixed published and unpublished links",
			markdown: "Read [[published]] and [[unpublished]]",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				if target == "published" {
					return &markdownv2.LinkResolverResult{
						URL:   "https://example.com/published",
						Label: "published",
					}, nil
				}
				publishAt := time.Date(2025, 11, 5, 14, 30, 0, 0, time.UTC)
				return &markdownv2.LinkResolverResult{
					URL:       "",
					Label:     "unpublished",
					PublishAt: &publishAt,
				}, nil
			},
			expected: "Read <a href=\"https://example.com/published\">published</a> and <u>unpublished</u>\n\n—————————\n🔜 Скоро выйдут:\n• <u>unpublished</u> — 5 ноября, 14:30\n\n📬 Подпишитесь, чтобы не пропустить",
			warnings: 0,
		},
		{
			name:     "unpublished link with custom label",
			markdown: "Read [[future-note|Custom Label]]",
			linkResolver: func(target string) (*markdownv2.LinkResolverResult, error) {
				publishAt := time.Date(2025, 12, 25, 18, 0, 0, 0, time.UTC)
				return &markdownv2.LinkResolverResult{
					URL:       "",
					Label:     "Custom Label",
					PublishAt: &publishAt,
				}, nil
			},
			expected: "Read <u>Custom Label</u>\n\n—————————\n🔜 Скоро выйдут:\n• <u>Custom Label</u> — 25 декабря, 18:00\n\n📬 Подпишитесь, чтобы не пропустить",
			warnings: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			convertor.SetLinkResolver(tt.linkResolver)
			res := convertor.Process(nvs.List[0])

			require.Len(t, res.Warnings, tt.warnings)
			require.Equal(t, tt.expected, res.Content)
		})
	}
}

func TestHTMLCustomEmoji(t *testing.T) {
	tests := []struct {
		name     string
		markdown string
		expected string
		warnings int
	}{
		{
			name:     "tg://emoji format",
			markdown: "Hello ![👋](tg://emoji?id=5368324170671202286) world",
			expected: `Hello <tg-emoji emoji-id="5368324170671202286">👋</tg-emoji> world`,
			warnings: 0,
		},
		{
			name:     "tg://emoji format with text alt",
			markdown: "![emoji](tg://emoji?id=5395478998320946882)",
			expected: `<tg-emoji emoji-id="5395478998320946882">emoji</tg-emoji>`,
			warnings: 0,
		},
		{
			name:     "ce.trip2g.com format",
			markdown: "Hello ![](https://ce.trip2g.com/5460736117236048513.webp) world",
			expected: `Hello <tg-emoji emoji-id="5460736117236048513"></tg-emoji> world`,
			warnings: 0,
		},
		{
			name:     "ce.trip2g.com with alt text",
			markdown: "Hello ![emoji](https://ce.trip2g.com/5460736117236048513.webp) world",
			expected: `Hello <tg-emoji emoji-id="5460736117236048513">emoji</tg-emoji> world`,
			warnings: 0,
		},
		{
			name:     "ce.trip2g.com with size suffix in alt",
			markdown: "Hello ![🔥|20x20](https://ce.trip2g.com/5460736117236048513.webp) world",
			expected: `Hello <tg-emoji emoji-id="5460736117236048513">🔥</tg-emoji> world`,
			warnings: 0,
		},
		{
			name:     "multiple ce.trip2g.com emojis",
			markdown: "![](https://ce.trip2g.com/111.webp)![](https://ce.trip2g.com/222.webp)",
			expected: `<tg-emoji emoji-id="111"></tg-emoji><tg-emoji emoji-id="222"></tg-emoji>`,
			warnings: 0,
		},
		{
			name:     "mixed emoji formats",
			markdown: "![👋](tg://emoji?id=123) and ![](https://ce.trip2g.com/456.webp)",
			expected: `<tg-emoji emoji-id="123">👋</tg-emoji> and <tg-emoji emoji-id="456"></tg-emoji>`,
			warnings: 0,
		},
		{
			name:     "unsupported image source",
			markdown: "![](https://example.com/image.png)",
			expected: ``,
			warnings: 1, // warned once per unsupported image (regression: was double-counted on exit visit)
		},
		{
			name:     "ce.trip2g.com wrong extension",
			markdown: "![](https://ce.trip2g.com/123.png)",
			expected: ``,
			warnings: 1, // warned once per unsupported image (regression: was double-counted on exit visit)
		},
		{
			name:     "ce.trip2g.com non-numeric id",
			markdown: "![](https://ce.trip2g.com/abc.webp)",
			expected: ``,
			warnings: 1, // warned once per unsupported image (regression: was double-counted on exit visit)
		},
		// Local asset tg_ce_*.webp format tests
		{
			name:     "local asset tg_ce format",
			markdown: "Hello ![](assets/tg_ce_5460736117236048513.webp) world",
			expected: `Hello <tg-emoji emoji-id="5460736117236048513"></tg-emoji> world`,
			warnings: 0,
		},
		{
			name:     "local asset tg_ce with alt text",
			markdown: "![🔥](tg_ce_123456789.webp)",
			expected: `<tg-emoji emoji-id="123456789">🔥</tg-emoji>`,
			warnings: 0,
		},
		{
			name:     "local asset tg_ce deep path",
			markdown: "![](some/deep/path/tg_ce_999.webp)",
			expected: `<tg-emoji emoji-id="999"></tg-emoji>`,
			warnings: 0,
		},
		{
			name:     "local asset tg_ce with size suffix",
			markdown: "![emoji|20x20](assets/tg_ce_5460736117236048513.webp)",
			expected: `<tg-emoji emoji-id="5460736117236048513">emoji</tg-emoji>`,
			warnings: 0,
		},
		{
			name:     "local asset tg_ce non-numeric id",
			markdown: "![](assets/tg_ce_abc.webp)",
			expected: ``,
			warnings: 1,
		},
		{
			name:     "local asset tg_ce wrong extension",
			markdown: "![](assets/tg_ce_123.png)",
			expected: ``,
			warnings: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			res := convertor.Process(nvs.List[0])

			require.Len(t, res.Warnings, tt.warnings)
			require.Equal(t, tt.expected, res.Content)
		})
	}
}

// TestHTMLCoverImageNoLeadingNewline tests that when an embedded image (used as cover)
// is at the start of content, there's no leading blank line in the output.
func TestHTMLCoverImageNoLeadingNewline(t *testing.T) {
	markdown := `![[glavnyj_nedostatok_viden_snaruzhi.webp]]
**🦄 Главный недостаток виден снаружи**`

	mdOptions := mdloader.Options{
		Sources: []mdloader.SourceFile{{
			Content: []byte(`---
title: "Test Post"
telegram_publish_at: 2026-01-24T08:52:00
telegram_publish_tags:
  - keeper_blog
---
` + markdown),
		}},
		Log: &logger.TestLogger{},
	}

	nvs, err := mdloader.Load(mdOptions)
	require.NoError(t, err)

	convertor := markdownv2.HTMLConverter{}
	res := convertor.Process(nvs.List[0])

	// Output should NOT start with newline - the cover image is removed,
	// and trimming should ensure no leading whitespace.
	expected := `<b>🦄 Главный недостаток виден снаружи</b>`

	require.Equal(t, expected, res.Content, "should not have leading newline after cover image removal")
}

// TestHTMLMediaFilesBlankLines tests that excessive blank lines are removed
// when media files (embedded wikilinks) are in the middle of content.
func TestHTMLMediaFilesBlankLines(t *testing.T) {
	markdown := `This post contains multiple media files.

The post type is: **media_group**

![[telegram_photo.png]]
![[telegram_photo2.jpg]]
![[telegram_video.mp4]]

Features:
- Multiple photos and videos (up to 10)
- Caption can be edited`

	mdOptions := mdloader.Options{
		Sources: []mdloader.SourceFile{{
			Content: []byte(`---
free: true
title: "Media Test"
---
` + markdown),
		}},
		Log: &logger.TestLogger{},
	}

	nvs, err := mdloader.Load(mdOptions)
	require.NoError(t, err)

	convertor := markdownv2.HTMLConverter{}
	res := convertor.Process(nvs.List[0])

	// Should not have more than 2 newlines in a row (no triple \n\n\n)
	require.NotContains(t, res.Content, "\n\n\n", "Should not have excessive blank lines")

	// Should have proper spacing between paragraphs (exactly 2 newlines)
	expected := `This post contains multiple media files.

The post type is: <b>media_group</b>

Features:
- Multiple photos and videos (up to 10)
- Caption can be edited`

	require.Equal(t, expected, res.Content)
}

func TestHTMLBlockAndSpoilerFormatting(t *testing.T) {
	tests := []struct {
		name     string
		markdown string
		expected string
	}{
		{
			name:     "hard break with two trailing spaces",
			markdown: "Hard line one  \nHard line two",
			expected: "Hard line one\nHard line two",
		},
		{
			name:     "hard break with trailing backslash",
			markdown: "Hard line one\\\nHard line two",
			expected: "Hard line one\nHard line two",
		},
		{
			name:     "heading becomes a bold line followed by a paragraph break",
			markdown: "## Заголовок\nText under it",
			expected: "<b>Заголовок</b>\n\nText under it",
		},
		{
			name:     "heading between paragraphs",
			markdown: "Intro\n\n### Section\n\nBody",
			expected: "Intro\n\n<b>Section</b>\n\nBody",
		},
		{
			name:     "heading interrupting a paragraph",
			markdown: "Intro\n# Section\nBody",
			expected: "Intro\n\n<b>Section</b>\n\nBody",
		},
		{
			name:     "heading keeps inline formatting",
			markdown: "## A *b* `c`",
			expected: "<b>A <i>b</i> <code>c</code></b>",
		},
		{
			name:     "thematic break separates blocks with an empty line",
			markdown: "Before\n\n---\nAfter",
			expected: "Before\n\nAfter",
		},
		{
			name:     "thematic break between blank lines",
			markdown: "Before\n\n---\n\nAfter",
			expected: "Before\n\nAfter",
		},
		{
			name:     "inline pipe spoiler",
			markdown: "a ||secret|| b",
			expected: "a <tg-spoiler>secret</tg-spoiler> b",
		},
		{
			name:     "pipe spoiler around formatting",
			markdown: "||**bold** text||",
			expected: "<tg-spoiler><b>bold</b> text</tg-spoiler>",
		},
		{
			name:     "two pipe spoilers in one paragraph",
			markdown: "||a|| and ||b||",
			expected: "<tg-spoiler>a</tg-spoiler> and <tg-spoiler>b</tg-spoiler>",
		},
		{
			name:     "pipe spoiler in a list item",
			markdown: "- ||x||\n- y",
			expected: "- <tg-spoiler>x</tg-spoiler>\n- y",
		},
		{
			name:     "unpaired pipes stay text",
			markdown: "a || b",
			expected: "a || b",
		},
		{
			name:     "pipes do not pair across formatting boundaries",
			markdown: "||a **b|| c**",
			expected: "||a <b>b|| c</b>",
		},
		{
			name:     "pipes in a code span stay text",
			markdown: "`a || b` and `c || d`",
			expected: "<code>a || b</code> and <code>c || d</code>",
		},
		{
			name:     "quote with an inline spoiler stays plain",
			markdown: "> a ||b|| c",
			expected: "<blockquote>a <tg-spoiler>b</tg-spoiler> c</blockquote>",
		},
		{
			name:     "quote with an inline spoiler and a trailing || is expandable",
			markdown: "> a ||b|| c\n> d||",
			expected: "<blockquote expandable>a <tg-spoiler>b</tg-spoiler> c\nd</blockquote>",
		},
		{
			name:     "one-line quote with an inline spoiler and a trailing ||",
			markdown: "> a ||b|| c||",
			expected: "<blockquote expandable>a <tg-spoiler>b</tg-spoiler> c</blockquote>",
		},
		{
			name:     "quote ending with || stays expandable",
			markdown: "> line\n> hidden||",
			expected: "<blockquote expandable>line\nhidden</blockquote>",
		},
		{
			name:     "blank line before a list is kept",
			markdown: "Intro\n\n- a\n- b",
			expected: "Intro\n\n- a\n- b",
		},
		{
			name:     "blank line before an ordered list is kept",
			markdown: "Intro\n\n1. a\n2. b",
			expected: "Intro\n\n1. a\n2. b",
		},
		{
			name:     "list right after a paragraph stays on the next line",
			markdown: "Intro\n- a\n- b",
			expected: "Intro\n- a\n- b",
		},
		{
			name:     "soft break",
			markdown: "one\ntwo",
			expected: "one\ntwo",
		},
		{
			name:     "single empty line",
			markdown: "one\n\ntwo",
			expected: "one\n\ntwo",
		},
		{
			name:     "multiple empty lines collapse",
			markdown: "one\n\n\n\ntwo",
			expected: "one\n\ntwo",
		},
		{
			name:     "highlight spoiler",
			markdown: "a ==secret== b",
			expected: `a <span class="tg-spoiler">secret</span> b`,
		},
		{
			name:     "collapsed callout",
			markdown: "> [!note]- Title\n> body",
			expected: "<blockquote expandable><b>Title</b>\nbody</blockquote>",
		},
		{
			name:     "custom emoji with size suffix",
			markdown: "Hot ![🔥|20x20](https://ce.trip2g.com/5460736117236048513.webp)",
			expected: `Hot <tg-emoji emoji-id="5460736117236048513">🔥</tg-emoji>`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mdOptions := mdloader.Options{
				Sources: []mdloader.SourceFile{{
					Content: []byte(`---
free: true
title: "Test"
---
` + tt.markdown),
				}},
				Log:     &logger.TestLogger{},
				Version: "latest",
			}

			nvs, err := mdloader.Load(mdOptions)
			require.NoError(t, err)

			convertor := markdownv2.HTMLConverter{}
			res := convertor.Process(nvs.List[0])

			require.Empty(t, res.Warnings)
			require.Equal(t, tt.expected, res.Content)
		})
	}
}
