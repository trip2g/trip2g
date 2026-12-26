package mcp

import (
	"context"
	"fmt"
	"maps"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"trip2g/internal/features"
	"trip2g/internal/model"
)

// This file holds the MCP tool catalog: what tools exist, how they are
// described to agents, and which of them a given caller may see. The
// descriptions and schemas here are the contract clients consume, so they are
// kept verbatim rather than generated.

var reservedMCPTools = map[string]bool{ //nolint:gochecknoglobals // immutable set of built-in tool names
	"list_notes":                true,
	"federated_list_notes":      true,
	"search":                    true,
	"similar":                   true,
	"note_html":                 true,
	"expand":                    true,
	"federated_search":          true,
	"federated_similar":         true,
	"federated_note_html":       true,
	"federated_expand":          true,
	"federated_instructions":    true,
	"federated_asset":           true,
	"graphql_introspection":     true,
	"graphql_request":           true,
	"federated_graphql_request": true,
	MCPMethodInitialize:         true,
}

// builtinTools returns the tools advertised by tools/list for this request.
// Registration (registerTools) is deliberately wider: a few tools are callable
// but unlisted, so the two sets are computed separately.
func builtinTools(ctx context.Context, env Env) []Tool {
	return append(staticTools(ctx, env), dynamicTools(ctx, env)...)
}

// staticTools returns the compiled-in tools. It reads the note corpus only for
// the language the search fields are described in.
func staticTools(ctx context.Context, env Env) []Tool { //nolint:funlen // flat declarative list of built-in tool schemas
	maxDepth := env.FederationMaxDepth()
	agentFields := agentFieldProperties(baseLanguage(env.LatestNoteViews().List))
	nestedKBIDNote := fmt.Sprintf("Connected base id; a nested base is 'peer/base', up to %d levels.", maxDepth)
	kbID := Property{Type: "string", Description: nestedKBIDNote}
	notePath := Property{Type: "string", Description: "Note path from a search result."}
	noteHref := Property{Type: "string", Description: "Href from a search result."}
	notePID := Property{Type: "number", Description: "Note id from a search result; prefer path."}
	noteID := Property{Type: "number", Description: "Same as pid."}
	remoteNoteID := Property{Type: "string", Description: "Same as pid, as a string."}
	tocPath := Property{
		Type:        "array",
		Description: `Section breadcrumb from a search match or expand, e.g. ["Chapter 1"]. Omit for the top.`,
		Items:       &Property{Type: "string"},
	}
	frontmatter := Property{
		Type:        "boolean",
		Description: "Also return the frontmatter keys the note shares (its share_frontmatter rule), as JSON.",
	}
	leafFrontmatter := Property{
		Type:        "boolean",
		Description: "When a section comes back in full, also return the frontmatter keys the note shares, as JSON.",
	}
	listFields := map[string]Property{
		"path_prefix":    {Type: "string", Description: "Literal, case-sensitive vault path prefix, e.g. docs/."},
		"updated_since":  {Type: "string", Description: "Include versions created on the server at or after this RFC3339 time."},
		"updated_before": {Type: "string", Description: "Include versions created before this RFC3339 time."},
		"limit":          {Type: "integer", Description: "Page size: 1 to 200, default 50."},
		"cursor":         {Type: "string", Description: "Use next_cursor from the previous page with the same base and filters."},
	}
	remoteListFields := maps.Clone(listFields)
	remoteListFields["kb_id"] = kbID
	tools := []Tool{
		{
			Name:        "list_notes",
			Description: "Browse searchable notes without a query, newest current version first. Read a note with note_html(path).",
			InputSchema: &InputSchema{Type: "object", Properties: listFields},
		},
		{
			Name:        "federated_list_notes",
			Description: "Browse one connected base as with list_notes. Read with federated_note_html(kb_id, path).",
			InputSchema: &InputSchema{Type: "object", Properties: remoteListFields, Required: []string{"kb_id"}},
		},
		{
			Name: "search",
			Description: "Search the notes. Each result has note_path and matches with a breadcrumb, toc_path, match_id and section_url. " +
				"Read a hit with note_html(path, toc_path) or note_html(match_id); walk a note with expand. " + agentFieldsNote,
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"query":        {Type: "string", Description: queryArgDescription},
					"limit":        {Type: "number", Description: "Default 6."},
					"detail_limit": {Type: "number", Description: "Results with full snippets; the rest are previews. Default 3."},
				},
				Required: []string{"query"},
			},
		},
		{
			Name:        "similar",
			Description: "Find notes related to one you have.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"path":    notePath,
					"href":    noteHref,
					"pid":     notePID,
					"note_id": noteID,
					"limit":   {Type: "number", Description: "Default 10."},
				},
			},
		},
		{
			Name:        "note_html",
			Description: "Read a note: whole by path, one section with toc_path, or the passage around a search hit with match_id.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"path":        notePath,
					"href":        noteHref,
					"pid":         notePID,
					"note_id":     noteID,
					"match_id":    {Type: "string", Description: "From a search match, 'p<pid>:c<chunk>'; enough alone."},
					"toc_path":    tocPath,
					"frontmatter": frontmatter,
				},
			},
		},
		{
			Name:        "expand",
			Description: "List a note's sections one level at a time; a section without subsections comes back in full. has_children says which is which.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"path":        notePath,
					"href":        noteHref,
					"pid":         notePID,
					"note_id":     noteID,
					"toc_path":    tocPath,
					"first":       {Type: "number", Description: "Only the oldest N subsections."},
					"last":        {Type: "number", Description: "Only the newest N subsections; the reply says what it left out."},
					"frontmatter": leafFrontmatter,
				},
			},
		},
		{
			Name:        "federated_search",
			Description: "Search connected knowledge bases: one with kb_id, some with kb_ids, or all. Results carry kb_id; read a hit with federated_note_html. " + agentFieldsNote,
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"query":        {Type: "string", Description: queryArgDescription},
					"kb_id":        kbID,
					"kb_ids":       {Type: "array", Items: &Property{Type: "string"}},
					"limit":        {Type: "number", Description: "Default 6."},
					"detail_limit": {Type: "number", Description: "Default 3."},
				},
				Required: []string{"query"},
			},
		},
		{
			Name:        "federated_similar",
			Description: "Find notes in a connected base related to one you have.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"kb_id":   kbID,
					"path":    notePath,
					"href":    noteHref,
					"pid":     notePID,
					"note_id": remoteNoteID,
					"limit":   {Type: "number"},
				},
				Required: []string{"kb_id"},
			},
		},
		{
			Name:        "federated_note_html",
			Description: "Read a note in a connected base, as note_html does.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"kb_id":       kbID,
					"path":        notePath,
					"href":        noteHref,
					"pid":         notePID,
					"note_id":     remoteNoteID,
					"match_id":    {Type: "string", Description: "From a search match."},
					"toc_path":    tocPath,
					"frontmatter": frontmatter,
				},
				Required: []string{"kb_id"},
			},
		},
		{
			Name:        "federated_expand",
			Description: "List a section level of a note in a connected base, as expand does.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"kb_id":       kbID,
					"path":        notePath,
					"href":        noteHref,
					"pid":         notePID,
					"note_id":     remoteNoteID,
					"toc_path":    tocPath,
					"first":       {Type: "number"},
					"last":        {Type: "number"},
					"frontmatter": leafFrontmatter,
				},
				Required: []string{"kb_id"},
			},
		},
		{
			Name:        "federated_instructions",
			Description: "Read a connected base's own conventions before searching it.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"kb_id": kbID,
				},
				Required: []string{"kb_id"},
			},
		},
		{
			Name: "federated_asset",
			Description: "Get a download URL, size and sha256 for one attachment listed in a federated_note_html result's assets. " +
				"Fetch it with curl; the URL needs no credential and expires soon. Directly connected bases only.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"kb_id":     {Type: "string", Description: "A directly connected base id."},
					"note_path": {Type: "string"},
					"name":      {Type: "string", Description: "One name from the note's assets."},
				},
				Required: []string{"kb_id", "note_path", "name"},
			},
		},
	}

	for i := range tools {
		if tools[i].Name == "search" || tools[i].Name == "federated_search" {
			maps.Copy(tools[i].InputSchema.Properties, agentFields)
		}
	}

	// The rerank argument is advertised ONLY where a cross-encoder sidecar is
	// actually configured. An argument the instance cannot honour is worse than
	// no argument: the agent burns a turn discovering that it did nothing.
	if rr := env.Features().VectorSearch.Reranker; rr.Enabled {
		rerankProp := Property{Type: "boolean", Description: rerankArgDescription(rr)}
		for i := range tools {
			if tools[i].Name == "search" || tools[i].Name == "federated_search" {
				tools[i].InputSchema.Properties["rerank"] = rerankProp
			}
		}
	}

	if env.FederatedGraphQLEnabled() {
		tools = append(tools, federatedGraphQLTool(nestedKBIDNote))
	}

	if mcpAdminToolsEnabled(ctx) {
		tools = append(tools, adminGraphQLTools()...)
	}

	return tools
}

const queryArgDescription = "The person's question as they asked it. Do not rewrite it."

const agentFieldsNote = "Each optional query field runs an extra search merged into the results."

// agentFieldProperties describes the optional query variants of search and
// federated_search. short_query feeds the full-text lane, the other two the
// vector lane (see sitesearch.Request). lang, when known, is written into each
// description so the agent writes the variants in the base's language.
func agentFieldProperties(lang string) map[string]Property {
	in := ""
	if lang != "" {
		in = " in " + lang
	}
	return map[string]Property{
		"short_query": {
			Type:        "string",
			Description: "Optional. 2-3 words" + in + " the answering note surely contains, in dictionary form.",
		},
		"rephrased_query": {
			Type:        "string",
			Description: "Optional. The question in other words" + in + ", with the canonical name of its subject.",
		},
		"expected_answer": {
			Type:        "string",
			Description: "Optional. A sentence" + in + " the answering note could contain, stated as fact.",
		},
	}
}

// baseLanguage names, in English, the language most notes declare in their
// lang field; a tie goes to the alphabetically first code. It is "" when no
// note declares one, and the raw code when the code is not a known language.
func baseLanguage(notes []*model.NoteView) string {
	counts := map[string]int{}
	for _, note := range notes {
		if note.Lang != "" {
			counts[note.Lang]++
		}
	}
	best := ""
	for lang, n := range counts {
		if n > counts[best] || (n == counts[best] && lang < best) {
			best = lang
		}
	}
	if best == "" {
		return ""
	}
	tag, err := language.Parse(best)
	if err != nil {
		return best
	}
	name := display.English.Languages().Name(tag)
	if name == "" {
		return best
	}
	return name
}

// rerankArgDescription spells out both the effective default and the price,
// because neither reaches the model on its own: this schema has no JSON Schema
// `default` keyword, and the cost lives in the deployment, not in the protocol.
// An agent that cannot see the cost switches reranking on by reflex, and every
// search silently becomes many seconds slower — so the number is stated in the
// units the agent controls, candidates.
func rerankArgDescription(rr features.RerankerConfig) string {
	const shared = "Second-stage cross-encoder rerank: re-scores the top candidates against the query as pairs, " +
		"which orders results more accurately than the vector stage alone. " +
		"Cost is linear in candidates — this instance reranks up to %d, " +
		"which on a CPU sidecar is roughly a second each (~%ds) and on a GPU sidecar far less. "

	if rr.Default {
		return fmt.Sprintf(shared+
			"DEFAULT ON here: omit the argument to rerank, pass false to skip it when a fast answer "+
			"matters more than the ordering.", rr.TopN, rr.TopN)
	}
	return fmt.Sprintf(shared+
		"DEFAULT OFF here: pass true only when the ordering you got back looks wrong and a better one "+
		"is worth the wait. Do not set it on every call.", rr.TopN, rr.TopN)
}

// dynamicTools lists the tools notes register through mcp_method frontmatter.
//
// Several notes can share an mcp_method (e.g. localized en/ru instruction
// notes) — handleDynamicMethod resolves to the first note in path-sorted order,
// so each method is listed once, keeping that same first note. Otherwise
// tools/list would return duplicate tool names.
func dynamicTools(ctx context.Context, env Env) []Tool {
	var tools []Tool
	seenMCPMethods := make(map[string]bool)
	for _, note := range env.LatestNoteViews().List {
		if note.MCPMethod == "" || reservedMCPTools[note.MCPMethod] {
			continue
		}
		if seenMCPMethods[note.MCPMethod] {
			continue
		}
		// Claim the method for this note before the read check so the first note
		// in path-sorted order always owns it — matching handleDynamicMethod,
		// which stops at that same first note whether or not it is readable.
		seenMCPMethods[note.MCPMethod] = true
		ok, err := canReadMCPNote(ctx, env, note)
		if err != nil || !ok {
			continue
		}
		desc := note.MCPDescription
		if desc == "" {
			desc = note.Title
		}
		tools = append(tools, Tool{
			Name:        note.MCPMethod,
			Description: desc,
			InputSchema: &InputSchema{Type: "object", Properties: map[string]Property{}},
		})
	}
	return tools
}
func federatedGraphQLTool(nestedKBIDNote string) Tool {
	return Tool{
		Name:        "federated_graphql_request",
		Description: "Forwards a read-only GraphQL query to a federation peer KB. Scoped to the caller's allowed subgraphs.",
		InputSchema: &InputSchema{
			Type: "object",
			Properties: map[string]Property{
				"kb_id":     {Type: "string", Description: nestedKBIDNote},
				"query":     {Type: "string", Description: "Read-only GraphQL query string"},
				"variables": {Type: "object", Description: "Optional variables map"},
			},
			Required: []string{"kb_id", "query"},
		},
	}
}
func adminGraphQLTools() []Tool {
	return []Tool{
		{
			Name:        "graphql_introspection",
			Description: "Find GraphQL types, queries and mutations whose names match a regexp, with the types they reference.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"pattern": {Type: "string"},
				},
				Required: []string{"pattern"},
			},
		},
		{
			Name:        "graphql_request",
			Description: "Run a GraphQL query or mutation as admin.",
			InputSchema: &InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"query":     {Type: "string"},
					"variables": {Type: "object"},
				},
				Required: []string{"query"},
			},
		},
	}
}
