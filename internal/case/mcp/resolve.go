package mcp

//go:generate go run github.com/matryer/moq -out mocks_test.go -pkg mcp_test . Env

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"trip2g/internal/case/canreadnote"
	"trip2g/internal/case/similarnotes"
	"trip2g/internal/case/sitesearch"
	"trip2g/internal/db"
	graphmodel "trip2g/internal/graph/model"
	"trip2g/internal/logger"
	"trip2g/internal/mdchunk"
	"trip2g/internal/metrics"
	"trip2g/internal/model"
	"trip2g/internal/openai"
	"trip2g/internal/ptr"
)

const (
	// Search and display limits.
	DefaultDisplayLimit      = 10
	DefaultSimilarLimit      = 10
	MaxSimilarLimit          = 100
	DefaultSearchLimit       = 6
	DefaultSearchDetailLimit = 3
	MaxSearchLimit           = 20

	// MCP method names.
	MCPMethodInitialize = "initialize"
	mcpMethodDiscover   = "server/discover"
	mcpMethodToolsList  = "tools/list"
	mcpMethodToolsCall  = "tools/call"
)

type Env interface {
	similarnotes.Env
	model.FederationClientFactory
	federatedAssetEnv
	SearchLatestNotes(query string, from, size int) ([]model.SearchResult, error)
	SearchLiveNotes(query string, from, size int) ([]model.SearchResult, error)
	LatestNoteChunks() []model.NoteChunk
	LiveNoteChunks() []model.NoteChunk
	LiveNoteViews() *model.NoteViews
	NoteCanRead(ctx context.Context) (func(note *model.NoteView) bool, error)
	OpenAI() *openai.Client
	SiteConfig(ctx context.Context) model.SiteConfig
	PublicURL() string
	NoteURL(note *model.NoteView) string
	Logger() logger.Logger
	FederationSecretByKBURL(ctx context.Context, kbURL string) (db.FederationSecret, bool, error)
	FederationSecretByKID(ctx context.Context, kid string) (db.FederationSecret, bool, error)
	ListFederationSecretSubgraphsByKID(ctx context.Context, kid string) ([]string, error)
	ClearFederationSecretPrev(ctx context.Context, arg db.ClearFederationSecretPrevParams) error
	FederationSecretByID(ctx context.Context, id int64) (db.FederationSecret, error)
	RotateFederationSecret(ctx context.Context, arg db.RotateFederationSecretParams) (int64, error)
	EncryptData([]byte) ([]byte, error)
	AuditLogger() logger.Logger
	DecryptData([]byte) ([]byte, error)
	FederationMaxDepth() int
	FederatedFanoutConcurrency() int
	FederatedFanoutLimit() int
	FederatedFanoutTimeout() time.Duration
	// Federated instructions cache (per kb_id path)
	CachedFederatedInstructions(kbID string) (model.FederationResult, bool)
	StoreFederatedInstructions(kbID string, result model.FederationResult)
	// API key auth
	ResolveAPIKey(ctx context.Context, value, action string) (*db.ApiKey, error)
	AdminByUserID(ctx context.Context, userID int64) (db.Admin, error)
	// Admin GraphQL tools
	GraphQLRequest(ctx context.Context, query string, variables map[string]any) ([]byte, error)
	// Federated GraphQL tools
	GraphQLRequestScoped(ctx context.Context, query string, variables map[string]any, allowedSubgraphs []string) ([]byte, error)
	FederatedGraphQLEnabled() bool
	MCPServerName() string
	// Prometheus metrics for the MCP endpoint; may be nil (record methods are nil-safe).
	MCPMetrics() *metrics.MCPMetrics
}

// unmarshalArgs unmarshals JSON arguments into the target type.
// Returns error response if unmarshaling fails.
func unmarshalArgs[T any](argsRaw json.RawMessage, id any, toolName string) (*T, *Response) {
	var args T
	err := json.Unmarshal(argsRaw, &args)
	if err != nil {
		resp := errorResponse(id, ErrCodeInvalidParams, fmt.Sprintf("Invalid %s arguments: %v", toolName, err))
		return nil, &resp
	}
	return &args, nil
}

// successResponse creates a successful JSON-RPC response.
func successResponse(id any, result any) Response {
	return Response{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
}

// textToolResult creates a CallToolResult with text content.
func textToolResult(text string) CallToolResult {
	return CallToolResult{
		Content: []Content{{Type: "text", Text: text}},
	}
}

func structuredToolResult(text string, structured any) CallToolResult {
	return CallToolResult{
		Content:           []Content{{Type: "text", Text: text}},
		StructuredContent: structured,
	}
}

// Resolve runs one JSON-RPC message against the MCP server and returns the
// response envelope, for a context that has already been authenticated.
//
// This is the package's use-case entry point. Endpoint.Handle is the HTTP
// adapter over the same core: it authenticates, forwards the client's own
// request so the transport applies real content negotiation, and writes the
// result back onto the fasthttp response.
func Resolve(ctx context.Context, env Env, req Request) Response {
	body, err := json.Marshal(req)
	if err != nil {
		return errorResponse(req.ID, ErrCodeInternal, "Internal Error")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpEndpointPath, bytes.NewReader(body))
	if err != nil {
		return errorResponse(req.ID, ErrCodeInternal, "Internal Error")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", streamableAcceptHeader)

	answer := serveJSONRPC(ctx, env, req, httpReq)

	// A notification is answered with 202 and no body; the zero Response is the
	// honest representation of "nothing came back".
	var resp Response
	if len(answer.body) == 0 || json.Unmarshal(answer.body, &resp) != nil {
		return Response{}
	}
	return resp
}

// initialization is what an initialize result carries beyond the protocol
// fields: the name the server reports and its instructions.
type initialization struct {
	ServerName   string `json:"server_name"`
	Instructions string `json:"instructions"`
}

// resolveInitialization reads the note whose mcp_method matches the target:
// its content, frontmatter stripped, is the instructions, and its mcp_name,
// when set, is the server name in place of the configured one.
// methodOverride comes from ?method= and selects a note other than the default
// `initialize` one.
//
// A non-nil *Error means the request must fail outright rather than be served
// without instructions — that only happens for an explicit override naming a
// note that is missing or unreadable. A missing default initialize note is not
// an error, it just yields no instructions.
func resolveInitialization(ctx context.Context, env Env, methodOverride string) (initialization, *Error) {
	target := methodOverride
	if target == "" {
		target = MCPMethodInitialize
	}

	result := initialization{ServerName: env.MCPServerName()}
	for _, note := range env.LatestNoteViews().List {
		if note.MCPMethod != target {
			continue
		}
		ok, err := canReadMCPNote(ctx, env, note)
		if err != nil {
			return initialization{}, &Error{Code: ErrCodeInternal, Message: "Instructions access check failed: " + err.Error()}
		}
		if !ok {
			// The note exists but the caller cannot read it. For an explicit
			// ?method= override that is an error; for default initialize it is
			// a silent skip.
			break
		}
		result.Instructions = stripFrontmatter(string(note.Content))
		if note.MCPName != "" {
			result.ServerName = note.MCPName
		}
		break
	}

	if methodOverride != "" && result.Instructions == "" {
		return initialization{}, &Error{Code: ErrCodeMethodNotFound, Message: "Method not found: " + methodOverride}
	}
	return result, nil
}

// toolHandler is the shape shared by every built-in tool implementation.
type toolHandler func(ctx context.Context, env Env, id any, argsRaw json.RawMessage) Response

// builtinToolHandlers maps a tool name to its implementation. The set is wider
// than what tools/list advertises: authorization is enforced per tool (either
// here or inside the handler), while listing is filtered separately.
func builtinToolHandlers() map[string]toolHandler {
	return map[string]toolHandler{
		"list_notes":                handleListNotes,
		"federated_list_notes":      handleFederatedListNotes,
		"search":                    handleSearch,
		"similar":                   handleSimilar,
		"note_html":                 handleNoteHTML,
		"expand":                    handleExpand,
		"federated_search":          handleFederatedSearch,
		"federated_similar":         handleFederatedSimilar,
		"federated_note_html":       handleFederatedNoteHTML,
		"federated_expand":          handleFederatedExpand,
		"federated_instructions":    handleFederatedInstructions,
		"federated_asset":           handleFederatedAsset,
		rotateSecretToolName:        handleRotateSecret,
		"federated_graphql_request": handleFederatedGraphQLRequest,
		"graphql_introspection": func(ctx context.Context, env Env, id any, argsRaw json.RawMessage) Response {
			if !mcpAdminToolsEnabled(ctx) {
				return errorResponse(id, ErrCodeMethodNotFound, "Method not found: graphql_introspection")
			}
			return handleGraphQLIntrospection(ctx, env, id, argsRaw)
		},
		// graphql_request serves two callers: a federation peer gets a
		// subgraph-scoped executor, an admin API key gets the full one.
		"graphql_request": func(ctx context.Context, env Env, id any, argsRaw json.RawMessage) Response {
			if fedAuth, ok := federationAuthFromContext(ctx); ok {
				if !env.FederatedGraphQLEnabled() {
					return errorResponse(id, ErrCodeMethodNotFound, "Method not found: graphql_request")
				}
				return handleGraphQLRequestScoped(ctx, env, id, argsRaw, fedAuth.AllowedSubgraphs)
			}
			if !mcpAdminToolsEnabled(ctx) {
				return errorResponse(id, ErrCodeMethodNotFound, "Method not found: graphql_request")
			}
			return handleGraphQLRequest(ctx, env, id, argsRaw)
		},
	}
}

// resolveSearchLimits normalises and clamps limit and detailLimit following the
// same pattern as handleSimilar's limit handling.
func resolveSearchLimits(log logger.Logger, limit, detailLimit int) (int, int) {
	if limit <= 0 {
		limit = DefaultSearchLimit
	} else if limit > MaxSearchLimit {
		log.Warn("search limit exceeds maximum, capping", "requested", limit, "max", MaxSearchLimit)
		limit = MaxSearchLimit
	}
	if detailLimit <= 0 {
		detailLimit = DefaultSearchDetailLimit
	}
	if detailLimit > limit {
		detailLimit = limit
	}
	return limit, detailLimit
}

func useLatestSearchCorpus(ctx context.Context, env Env) bool {
	return env.SiteConfig(ctx).ShowDraftVersions || mcpAPIKeyAuthed(ctx)
}

func handleSearch(ctx context.Context, env Env, id any, argsRaw json.RawMessage) Response {
	log := logger.WithPrefix(env.Logger(), "mcp:handleSearch")

	args, errResp := unmarshalArgs[model.MCPSearchParams](argsRaw, id, "search")
	if errResp != nil {
		return *errResp
	}

	if args.Query == "" {
		return errorResponse(id, ErrCodeInvalidParams, "query is required")
	}

	// Shared retrieval core (text + vector + RRF + rerank), same as the site
	// search, and the same corpus rule: instances that show draft versions
	// search latest for everyone, API-key clients always get latest, everyone
	// else gets the live corpus, like anonymous site visitors.
	useLatest := useLatestSearchCorpus(ctx, env)
	retrieveReq := sitesearch.Request{
		Query:          args.Query,
		UseLatest:      useLatest,
		Rerank:         args.Rerank,
		ShortQuery:     args.ShortQuery,
		RephrasedQuery: args.RephrasedQuery,
		ExpectedAnswer: args.ExpectedAnswer,
	}
	results, _, err := sitesearch.Retrieve(ctx, env, retrieveReq)
	if err != nil {
		log.Error("search failed", "error", err, "query", args.Query)
		return errorResponse(id, ErrCodeInternal, "Search failed: "+err.Error())
	}

	results, err = filterSearchResults(ctx, env, results)
	if err != nil {
		log.Error("search access check failed", "error", err, "query", args.Query)
		return errorResponse(id, ErrCodeInternal, "Search failed: "+err.Error())
	}

	chunks := env.LiveNoteChunks()
	if useLatest {
		chunks = env.LatestNoteChunks()
	}

	limit, detailLimit := resolveSearchLimits(log, args.Limit, args.DetailLimit)
	payload := buildSearchPayload(args.Query, results, env.NoteURL, chunks, limit, detailLimit)
	metricsFromContext(ctx).ObserveSearchResults("search", len(payload.Results))
	recordFederatedSearchServed(ctx, results, len(payload.Results))

	log.Debug("search completed", "query", args.Query, "results", len(results))

	return successResponse(id, structuredToolResult(searchResultsText(args.Query, payload.Results), payload))
}

// searchResultsText renders the text block of a search response: what a client
// that never reads the structured payload has to navigate by.
func searchResultsText(query string, results []SearchResultItem) string {
	if len(results) == 0 {
		return "No results found for: " + query
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d notes:\n\n", len(results))
	for i, r := range results {
		fmt.Fprintf(&sb, "%d. %s\n   %s\n   %s\n", i+1, r.Title, r.NotePath, r.URL)
		if r.Kind == kindFederationKB {
			sb.WriteString("   kind: " + kindFederationKB + " · " + federationPointerHint(r.KBID) + "\n")
		}
		if len(r.Matches) > 0 {
			fmt.Fprintf(&sb, "   %s\n", r.Matches[0].Snippet)
			if r.Matches[0].MatchID != "" {
				fmt.Fprintf(&sb, "   match_id: %s\n", r.Matches[0].MatchID)
			}
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func searchableMCPNote(note *model.NoteView) bool {
	return note != nil && !note.IsSystem() && !note.ExcludeSearch && note.MCPMethod == ""
}

func filterSearchResults(ctx context.Context, env Env, results []model.SearchResult) ([]model.SearchResult, error) {
	filtered := make([]model.SearchResult, 0, len(results))
	for _, r := range results {
		if !searchableMCPNote(r.NoteView) {
			continue
		}
		ok, err := canReadMCPNote(ctx, env, r.NoteView)
		if err != nil {
			return nil, fmt.Errorf("check note access: %w", err)
		}
		if ok {
			r.NoteView = readableNote(ctx, env, r.NoteView)
			filtered = append(filtered, r)
		}
	}
	return filtered, nil
}

type federationAuthContextKey struct{}

type federationAuthContext struct {
	KID              string
	AllowedSubgraphs []string
	SecretID         int64
	BodyBound        bool
}

func contextWithFederationAuth(ctx context.Context, auth federationAuth) context.Context {
	return context.WithValue(ctx, federationAuthContextKey{}, federationAuthContext{
		KID:              auth.KID,
		AllowedSubgraphs: append([]string(nil), auth.AllowedSubgraphs...),
		SecretID:         auth.SecretID,
		BodyBound:        auth.BodyBound,
	})
}

func federationAuthFromContext(ctx context.Context) (federationAuthContext, bool) {
	auth, ok := ctx.Value(federationAuthContextKey{}).(federationAuthContext)
	return auth, ok
}

type mcpAPIKeyAuthContextKey struct{}

type mcpAPIKeyAuthInfo struct {
	adminTools bool
}

func contextWithMCPAPIKeyAuth(ctx context.Context, adminTools bool) context.Context {
	return context.WithValue(ctx, mcpAPIKeyAuthContextKey{}, mcpAPIKeyAuthInfo{adminTools: adminTools})
}

func mcpAPIKeyAuthed(ctx context.Context) bool {
	_, ok := ctx.Value(mcpAPIKeyAuthContextKey{}).(mcpAPIKeyAuthInfo)
	return ok
}

func mcpAdminToolsEnabled(ctx context.Context) bool {
	info, ok := ctx.Value(mcpAPIKeyAuthContextKey{}).(mcpAPIKeyAuthInfo)
	return ok && info.adminTools
}

type federationDepthContextKey struct{}

func contextWithFederationDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, federationDepthContextKey{}, depth)
}

// FederationDepthFromContext returns the federation hop depth stored in ctx, or 0 if not set.
func FederationDepthFromContext(ctx context.Context) int {
	depth, _ := ctx.Value(federationDepthContextKey{}).(int)
	return depth
}

// mcpNoteReader is the only thing canReadMCPNote needs from an env, so every
// caller on the MCP surface can reach it — including accessibleKBNotes, whose
// own env is narrower than Env.
type mcpNoteReader interface {
	CanReadNote(ctx context.Context, note *model.NoteView) (bool, error)
}

func canReadMCPNote(ctx context.Context, env mcpNoteReader, note *model.NoteView) (bool, error) {
	if mcpAPIKeyAuthed(ctx) {
		return true, nil // API key = admin, sees all notes
	}
	if auth, ok := federationAuthFromContext(ctx); ok {
		return canreadnote.ResolveWithSubgraphs(ctx, env, note, auth.AllowedSubgraphs)
	}
	return env.CanReadNote(ctx, note)
}

func buildSearchPayload(
	query string,
	results []model.SearchResult,
	noteURL func(*model.NoteView) string,
	chunks []model.NoteChunk,
	limit, detailLimit int,
) SearchResultPayload {
	payload := SearchResultPayload{Query: query}
	count := 0
	for _, r := range results {
		if r.NoteView == nil {
			continue
		}
		if count >= limit {
			break
		}

		item := searchResultItemFromNote(r.NoteView, r.Score, noteURL)
		if count < detailLimit && len(r.ContentSegments) > 0 {
			// Full detail: include the snippet Match.
			segments := r.ContentSegments
			match := SearchMatch{
				Snippet:      model.HighlightHTML(segments),
				ContextWords: 10,
			}
			chunkIndex := -1 // -1 = no chunk resolved (chunk indices are 0-based)
			if r.ChunkIndex != nil {
				chunkIndex = *r.ChunkIndex
			} else if nearest, ok := nearestChunkIndexForSnippet(r.NoteView, html.EscapeString(model.SegmentsText(segments)), chunks); ok {
				chunkIndex = nearest
			}
			if chunkIndex >= 0 {
				// Only chunk-based ids: note_html can't resolve anything else,
				// so an unresolved snippet gets no match_id at all.
				match.MatchID = fmt.Sprintf("p%d:c%d", r.NoteView.PathID, chunkIndex)
				match.ChunkIndex = chunkIndex
			}
			chunkContent := chunkContentByIndex(r.NoteView, chunkIndex, chunks)
			match.TOCPath = snippetTocPath(r.NoteView, segments, chunkContent)
			match.SectionURL = sectionAnchorURL(r.NoteView, match.TOCPath, noteURL)
			item.Matches = append(item.Matches, match)
		}
		// Beyond detailLimit: item.Matches stays nil (lightweight preview).
		payload.Results = append(payload.Results, item)
		count++
	}
	return payload
}

// chunkContentByIndex returns the Content of the chunk for the given note at
// chunkIndex, or "" when chunkIndex is negative (meaning no chunk was resolved)
// or the chunk is not found. Chunk indices are 0-based.
func chunkContentByIndex(note *model.NoteView, chunkIndex int, chunks []model.NoteChunk) string {
	if note == nil || chunkIndex < 0 || len(chunks) == 0 {
		return ""
	}
	for _, chunk := range chunks {
		if chunk.NotePath == note.Path && chunk.ChunkIndex == chunkIndex {
			return chunk.Content
		}
	}
	return ""
}

func nearestChunkIndexForSnippet(note *model.NoteView, snippet string, chunks []model.NoteChunk) (int, bool) {
	normalizedSnippet := normalizeSearchSnippet(snippet)
	if normalizedSnippet == "" {
		return 0, false
	}

	bestIndex := -1
	bestScore := 0
	secondScore := 0

	for _, chunk := range chunks {
		if chunk.NotePath != note.Path {
			continue
		}
		normalizedChunk := normalizeSearchSnippet(sitesearch.SnippetFromChunk(chunk.Content, 400))
		if normalizedChunk == "" {
			continue
		}

		var score int
		if strings.Contains(normalizedChunk, normalizedSnippet) || strings.Contains(normalizedSnippet, normalizedChunk) {
			score = 1000 + len(normalizedSnippet)
		} else {
			score = overlapTokenScore(normalizedSnippet, normalizedChunk)
		}

		if score > bestScore {
			secondScore = bestScore
			bestScore = score
			bestIndex = chunk.ChunkIndex
		} else if score > secondScore {
			secondScore = score
		}
	}

	if bestIndex < 0 {
		return 0, false
	}
	// Conservative gate: require a clear winner and non-trivial overlap.
	if bestScore < 3 || bestScore-secondScore < 2 {
		return 0, false
	}
	return bestIndex, true
}

func normalizeSearchSnippet(s string) string {
	replacer := strings.NewReplacer("<mark>", "", "</mark>", "")
	s = replacer.Replace(s)
	s = sitesearch.TrimWhitespace(strings.ToLower(s))
	return s
}

func overlapTokenScore(a string, b string) int {
	wordsA := strings.Fields(a)
	wordsB := strings.Fields(b)
	if len(wordsA) == 0 || len(wordsB) == 0 {
		return 0
	}

	setB := make(map[string]struct{}, len(wordsB))
	for _, word := range wordsB {
		if len([]rune(word)) < 4 {
			continue
		}
		setB[word] = struct{}{}
	}

	score := 0
	for _, word := range wordsA {
		if len([]rune(word)) < 4 {
			continue
		}
		if _, ok := setB[word]; ok {
			score++
		}
	}
	return score
}

func searchResultItemFromNote(note *model.NoteView, score float64, noteURL func(*model.NoteView) string) SearchResultItem {
	item := SearchResultItem{
		Title:    note.Title,
		NoteID:   note.PathID,
		NotePath: note.Path,
		Href:     note.Permalink,
		URL:      noteURL(note),
		Kind:     noteKind(note),
		Score:    score,
		// The size of the note a whole-note read returns, so an agent can tell
		// a note worth opening section by section from one worth reading whole.
		SizeTokens: mdchunk.EstimateTokens(stripFrontmatter(string(note.Content))),
		Sections:   len(navigableHeadings(note)),
	}
	if kb := model.NewMCPFederationNote(note); kb != nil {
		item.Kind = kindFederationKB
		// A pointer note's own address, relative to this hub. Federation hops
		// prefix their local segment onto it on the way back to the caller.
		item.KBID = kb.ID
		item.Federation = &FederationRef{
			KBID:             kb.ID,
			KBURL:            kb.URL,
			AgentInstruction: federationAgentInstruction(kb.ID),
		}
	}
	return item
}

const kindFederationKB = "federation_kb"

// pointerHintMark is the part of a pointer hint that follows the kb_id; the
// hop rewrite keys on it to find the id it has to compose.
const pointerHintMark = " → federated_search(kb_id="

// federationPointerHint is the one line of text that tells a client which
// kb_id a pointer note stands for and what to call with it. Text-only clients
// never see the structured payload, so search, similar and note_html all print
// it, and a hop rewrites it into the caller's frame (prefixPointerHints).
func federationPointerHint(kbID string) string {
	return fmt.Sprintf("kb_id: %s%s%q)", kbID, pointerHintMark, kbID)
}

// pointerNoteText prepends the pointer hint to the text content of a note that
// is a federation pointer, so opening the note reveals how to address the base.
func pointerNoteText(note *model.NoteView, text string) string {
	kb := model.NewMCPFederationNote(note)
	if kb == nil {
		return text
	}
	return "federation pointer · " + federationPointerHint(kb.ID) + "\n\n" + text
}

func federationAgentInstruction(kbID string) string {
	return fmt.Sprintf(
		`This is a knowledge base pointer. To search inside it, call federated_search with kb_id="%s". To open notes from it, call federated_note_html(path=..., kb_id="%s").`,
		kbID,
		kbID,
	)
}

func noteKind(note *model.NoteView) string {
	path := strings.ToLower(note.Path)
	if strings.Contains(note.Path, "Книги/") || strings.Contains(path, "meditations") {
		return "source"
	}
	if note.IsIndex {
		return "index"
	}
	return "note"
}

func handleSimilar(ctx context.Context, env Env, id any, argsRaw json.RawMessage) Response {
	log := logger.WithPrefix(env.Logger(), "mcp:handleSimilar")

	args, errResp := unmarshalArgs[model.MCPSimilarParams](argsRaw, id, "similar")
	if errResp != nil {
		return *errResp
	}

	if args.Path == "" && args.Href == "" && args.PID.IsZero() && args.NoteID.IsZero() {
		return errorResponse(id, ErrCodeInvalidParams, "one of pid, note_id, path, or href is required")
	}

	noteViews := env.LatestNoteViews()
	sourceNote := resolveSimilarReference(noteViews, *args)
	if sourceNote == nil {
		log.Warn("source note not found", "path", args.Path, "href", args.Href, "pid", args.PID, "note_id", args.NoteID)
		return errorResponse(id, ErrCodeInvalidParams, "Source note not found")
	}
	canReadSource, err := canReadMCPNote(ctx, env, sourceNote)
	if err != nil {
		log.Error("source note access check failed", "error", err, "path", sourceNote.Path)
		return errorResponse(id, ErrCodeInternal, "Similar search failed: "+err.Error())
	}
	if !canReadSource {
		log.Warn("source note access denied", "path", args.Path, "href", args.Href, "pid", args.PID, "note_id", args.NoteID)
		return errorResponse(id, ErrCodeInvalidParams, "Source note not found")
	}

	// Validate and normalize limit
	limit := args.Limit
	if limit <= 0 {
		limit = DefaultSimilarLimit
	} else if limit > MaxSimilarLimit {
		log.Warn("limit exceeds maximum, capping", "requested", limit, "max", MaxSimilarLimit)
		limit = MaxSimilarLimit
	}

	input := graphmodel.SimilarNotesInput{
		Path:  similarSourcePath(sourceNote),
		Limit: ptr.To(int32(limit)),
	}

	results, err := similarnotes.Resolve(ctx, env, input)
	if err != nil {
		log.Error("similar search failed", "error", err, "path", input.Path)
		return errorResponse(id, ErrCodeInternal, "Similar search failed: "+err.Error())
	}
	metricsFromContext(ctx).ObserveSearchResults("similar", len(results))
	recordFederatedSimilarServed(ctx, results)

	// Format response
	var sb strings.Builder
	if len(results) == 0 {
		sb.WriteString("No similar notes found")
	} else {
		sb.WriteString(fmt.Sprintf("Found %d similar notes:\n\n", len(results)))
		for i, r := range results {
			note := r.Note.NoteView
			sb.WriteString(fmt.Sprintf("%d. %s (%.2f)\n   %s\n   %s\n", i+1, note.Title, r.Score, note.Path, env.NoteURL(note)))
			if kb := model.NewMCPFederationNote(note); kb != nil {
				sb.WriteString("   kind: " + kindFederationKB + " · " + federationPointerHint(kb.ID) + "\n")
			}
			sb.WriteString("\n")
		}
	}

	log.Debug("similar search completed", "path", input.Path, "results", len(results))

	return successResponse(id, structuredToolResult(sb.String(), buildSimilarPayload(sourceNote, results, env.NoteURL)))
}

func resolveSimilarReference(noteViews *model.NoteViews, args model.MCPSimilarParams) *model.NoteView {
	id := args.PID.Value
	if id == 0 {
		id = args.NoteID.Value
	}
	if id != 0 {
		return noteViews.GetByPathID(id)
	}
	if args.Path != "" {
		if note := noteViews.PathMap[args.Path]; note != nil {
			return note
		}
		if note := noteViews.GetByPath(args.Path); note != nil {
			return note
		}
		return noteByLoosePath(noteViews, args.Path)
	}
	if args.Href != "" {
		return noteViews.GetByPath(args.Href)
	}
	return nil
}

func similarSourcePath(note *model.NoteView) string {
	if note.Path != "" {
		return note.Path
	}
	return note.Permalink
}

func buildSimilarPayload(sourceNote *model.NoteView, results []graphmodel.SimilarNote, noteURL func(*model.NoteView) string) SimilarResultPayload {
	payload := SimilarResultPayload{
		Source: searchResultItemFromNote(sourceNote, 1, noteURL),
	}
	for _, r := range results {
		if r.Note == nil || r.Note.NoteView == nil {
			continue
		}
		payload.Results = append(payload.Results, searchResultItemFromNote(r.Note.NoteView, r.Score, noteURL))
	}
	return payload
}

func handleNoteHTML(ctx context.Context, env Env, id any, argsRaw json.RawMessage) Response {
	log := logger.WithPrefix(env.Logger(), "mcp:handleNoteHTML")

	args, errResp := unmarshalArgs[model.MCPNoteHTMLParams](argsRaw, id, "note_html")
	if errResp != nil {
		return *errResp
	}

	if args.Path == "" && args.Href == "" && args.PID.Value == 0 && args.PID.Raw == "" &&
		args.NoteID.Value == 0 && args.NoteID.Raw == "" && args.MatchID == "" {
		return errorResponse(id, ErrCodeInvalidParams, "one of pid, note_id, path, href, or match_id is required")
	}

	noteViews := env.LatestNoteViews()
	note := resolveNoteReference(noteViews, *args)
	if note == nil {
		log.Warn("note not found", "path", args.Path, "href", args.Href, "pid", args.PID.Value, "pid_raw", args.PID.Raw, "note_id", args.NoteID.Value)
		if args.PID.Raw != "" && args.PID.Value == 0 {
			return errorResponse(id, ErrCodeInvalidParams,
				fmt.Sprintf("pid %q is not a note id; note ids are numbers from search results — chunk refs like \"p36:c2\" go in match_id", args.PID.Raw))
		}
		if args.MatchID != "" {
			return errorResponse(id, ErrCodeInvalidParams, fmt.Sprintf(
				"Note not found: match_id %q does not resolve here; ids from federated_search results belong to that base — "+
					"open them with federated_note_html(kb_id=<result.kb_id>, match_id=%q)",
				args.MatchID, args.MatchID))
		}
		return errorResponse(id, ErrCodeInvalidParams, "Note not found")
	}
	canRead, err := canReadMCPNote(ctx, env, note)
	if err != nil {
		log.Error("note access check failed", "error", err, "path", note.Path)
		return errorResponse(id, ErrCodeInternal, "Note HTML failed: "+err.Error())
	}
	if !canRead {
		log.Warn("note access denied", "path", args.Path, "href", args.Href, "pid", args.PID.Value, "note_id", args.NoteID.Value)
		return errorResponse(id, ErrCodeInvalidParams, "Note not found")
	}

	note = readableNote(ctx, env, note)

	log.Debug("note html retrieved", "path", note.Path, "pid", note.PathID)

	resp := noteHTMLAnswer(env, log, id, note, args)
	if resp.Error == nil {
		recordFederatedNoteServed(ctx, note)
	}
	return resp
}

// noteHTMLAnswer reads a note the caller is allowed to see: a section, a
// focused chunk window, or the whole note.
func noteHTMLAnswer(env Env, log logger.Logger, id any, note *model.NoteView, args *model.MCPNoteHTMLParams) Response {
	frontmatter, err := sharedFrontmatter(note, args.Frontmatter)
	if err != nil {
		log.Error("shared frontmatter failed", "error", err, "path", note.Path)
		return errorResponse(id, ErrCodeInternal, "Note HTML failed: "+err.Error())
	}

	// An explicit toc_path is navigation and wins over a match_id replayed
	// from an earlier call; otherwise the same chunk comes back on every read.
	if len(args.TocPath) > 0 {
		if _, text, ok := sectionRead(note, args.TocPath); ok {
			return successResponse(id, noteReadResult(note, text, frontmatter))
		}
		log.Warn("toc_path did not resolve", "path", note.Path, "toc_path", args.TocPath)
		return errorResponse(id, ErrCodeInvalidParams, sectionNotFoundMessage(note, args.TocPath))
	}

	// A pointer miss must never silently dump the full note: that converts a
	// ~300-token read into the whole-note anti-pattern. Fail loud and cheap.
	if args.MatchID != "" {
		if focused, ok := focusedChunkWindow(note, args.MatchID, env.LatestNoteChunks()); ok {
			return successResponse(id, noteReadResult(note, pointerNoteText(note, focused), frontmatter))
		}
		log.Warn("match_id did not resolve", "path", note.Path, "match_id", args.MatchID)
		return errorResponse(id, ErrCodeInvalidParams,
			fmt.Sprintf("no focused window for match_id %q; %s", args.MatchID, topLevelSectionsNudge(note)))
	}

	// A resolved note with no rendered content must fail loud: silent empty
	// success poisons downstream consumers that treat text:"" as the note body.
	if len(note.HTML) == 0 {
		log.Warn("note has no rendered content", "path", note.Path, "pid", note.PathID)
		return errorResponse(id, ErrCodeInvalidParams,
			fmt.Sprintf("note %q resolved but has no rendered content", note.Path))
	}

	return successResponse(id, noteReadResult(note, pointerNoteText(note, string(note.HTML)), frontmatter))
}

// sectionRead is the one way a section is read by toc_path: note_html and a
// leaf expand return exactly this text, so the two never drift apart.
// It returns the section HTML and the text the caller answers with.
func sectionRead(note *model.NoteView, tocPath []string) (string, string, bool) {
	sectionHTML := sectionHTMLByTocPath(string(note.HTML), tocPath)
	if sectionHTML == "" {
		return "", "", false
	}
	return sectionHTML, pointerNoteText(note, sectionHTML), true
}

func sectionNotFoundMessage(note *model.NoteView, tocPath []string) string {
	return fmt.Sprintf("section not found for toc_path [%s]; %s", strings.Join(tocPath, " > "), topLevelSectionsNudge(note))
}

// topLevelSectionsNudge is the cheap (~30 token) expand-shaped hint returned on
// a pointer miss instead of the full note.
func topLevelSectionsNudge(note *model.NoteView) string {
	children := tocChildren(note, nil)
	if len(children) == 0 {
		return "the note has no sections; call note_html without toc_path to read the whole note"
	}
	titles := make([]string, 0, len(children))
	for _, c := range children {
		titles = append(titles, c.Title)
	}
	return "top-level sections: " + strings.Join(titles, ", ") + " — navigate with expand or note_html(toc_path=[...])"
}

func handleExpand(ctx context.Context, env Env, id any, argsRaw json.RawMessage) Response {
	log := logger.WithPrefix(env.Logger(), "mcp:handleExpand")

	args, errResp := unmarshalArgs[model.MCPExpandParams](argsRaw, id, "expand")
	if errResp != nil {
		return *errResp
	}

	if args.Path == "" && args.Href == "" && args.PID.IsZero() && args.NoteID.IsZero() {
		return errorResponse(id, ErrCodeInvalidParams, "one of pid, note_id, path, or href is required")
	}

	noteViews := env.LatestNoteViews()
	note := resolveNoteReference(noteViews, model.MCPNoteHTMLParams{
		Path:   args.Path,
		Href:   args.Href,
		PID:    args.PID,
		NoteID: args.NoteID,
	})
	if note == nil {
		log.Warn("note not found", "path", args.Path, "href", args.Href, "pid", args.PID, "note_id", args.NoteID)
		return errorResponse(id, ErrCodeInvalidParams, "Note not found")
	}
	canRead, err := canReadMCPNote(ctx, env, note)
	if err != nil {
		log.Error("note access check failed", "error", err, "path", note.Path)
		return errorResponse(id, ErrCodeInternal, "Expand failed: "+err.Error())
	}
	if !canRead {
		log.Warn("note access denied", "path", args.Path, "href", args.Href, "pid", args.PID, "note_id", args.NoteID)
		return errorResponse(id, ErrCodeInvalidParams, "Note not found")
	}

	note = readableNote(ctx, env, note)

	children := tocChildren(note, args.TocPath)
	total := len(children)
	children, omitted := boundChildren(children, args.First, args.Last)
	payload := ExpandPayload{
		NoteID:        note.PathID,
		NotePath:      note.Path,
		TocPath:       args.TocPath,
		Children:      children,
		TotalChildren: total,
		Omitted:       omitted,
	}
	// A section with no subsections is a leaf: the only thing left to do with
	// it is read it, so answer the read here instead of nudging the agent into
	// a note_html call with the very same arguments. A path that names no
	// section fails loud, same as note_html.
	if len(children) == 0 && len(args.TocPath) > 0 {
		sectionHTML, text, ok := sectionRead(note, args.TocPath)
		if !ok {
			log.Warn("toc_path did not resolve", "path", note.Path, "toc_path", args.TocPath)
			return errorResponse(id, ErrCodeInvalidParams, sectionNotFoundMessage(note, args.TocPath))
		}
		frontmatter, fmErr := sharedFrontmatter(note, args.Frontmatter)
		if fmErr != nil {
			log.Error("shared frontmatter failed", "error", fmErr, "path", note.Path)
			return errorResponse(id, ErrCodeInternal, "Expand failed: "+fmErr.Error())
		}
		payload.SectionHTML = sectionHTML
		payload.Frontmatter = frontmatter
		log.Debug("expand read a leaf", "path", note.Path, "toc_path", args.TocPath)
		recordFederatedNoteServed(ctx, note)
		return successResponse(id, structuredToolResult(withFrontmatterLine(text, frontmatter), payload))
	}
	log.Debug("expand completed", "path", note.Path, "toc_path", args.TocPath, "children", len(children), "total", total, "omitted", omitted)
	recordFederatedNoteServed(ctx, note)
	return successResponse(id, structuredToolResult(expandSummary(note, args.TocPath, children, total, args.First, omitted), payload))
}

// boundChildren keeps the oldest first and the newest last, and says how many
// it left between them. Asking for more than there is asks for everything: two
// bounds that meet or overlap leave no gap, so the listing comes back whole
// rather than with a run repeated in it.
func boundChildren(children []TOCNode, first, last int) ([]TOCNode, int) {
	if first < 0 {
		first = 0
	}
	if last < 0 {
		last = 0
	}
	if first == 0 && last == 0 {
		return children, 0
	}
	total := len(children)
	if first+last >= total {
		return children, 0
	}
	bounded := make([]TOCNode, 0, first+last)
	bounded = append(bounded, children[:first]...)
	bounded = append(bounded, children[total-last:]...)
	return bounded, total - first - last
}

// expandSummary renders a short human-readable view of an expand result for the
// text content block; the structured payload carries the machine-readable tree.
func expandSummary(note *model.NoteView, parentPath []string, children []TOCNode, total, first, omitted int) string {
	where := "top level"
	if len(parentPath) > 0 {
		where = strings.Join(parentPath, " > ")
	}
	var sb strings.Builder
	if len(children) == 0 {
		fmt.Fprintf(&sb, "%s — %q has no sections; read the note with note_html without toc_path.", note.Title, where)
		return sb.String()
	}
	switch {
	case omitted == 0:
		fmt.Fprintf(&sb, "%s — %q, %d subsection(s):\n", note.Title, where, len(children))
	case first == 0:
		// Say it is partial in the line the caller reads first. A bounded
		// listing that announces itself as the whole thing sends the caller
		// away believing the older sections are not there.
		fmt.Fprintf(&sb, "%s — %q, newest %d of %d subsection(s):\n", note.Title, where, len(children), total)
	case len(children) == first:
		fmt.Fprintf(&sb, "%s — %q, oldest %d of %d subsection(s):\n", note.Title, where, first, total)
	default:
		fmt.Fprintf(&sb, "%s — %q, oldest %d and newest %d of %d subsection(s):\n",
			note.Title, where, first, len(children)-first, total)
	}
	for i, c := range children {
		// The gap goes where it falls, so a reader walking the list sees the
		// break rather than two dates that look consecutive and are not.
		if omitted > 0 && first > 0 && i == first {
			fmt.Fprintf(&sb, "- … %d subsection(s) not listed …\n", omitted)
		}
		marker := ""
		if c.HasChildren {
			marker = " (has subsections)"
		}
		// The preview goes on its own line so the bullet line is exactly the
		// title an agent has to copy into toc_path.
		fmt.Fprintf(&sb, "- %s%s\n", c.Title, marker)
		if c.Preview != "" {
			fmt.Fprintf(&sb, "    preview: %s\n", c.Preview)
		}
	}
	return sb.String()
}

func focusedChunkWindow(note *model.NoteView, matchID string, chunks []model.NoteChunk) (string, bool) {
	pathID, chunkIndex, ok := parseChunkMatchID(matchID)
	if !ok || pathID != note.PathID {
		return "", false
	}

	relevant := make([]string, 0, 3)
	for _, chunk := range chunks {
		if chunk.NotePath != note.Path {
			continue
		}
		if chunk.ChunkIndex < chunkIndex-1 || chunk.ChunkIndex > chunkIndex+1 {
			continue
		}
		relevant = append(relevant, sitesearch.SnippetFromChunk(chunk.Content, 400))
	}
	if len(relevant) == 0 {
		return "", false
	}
	return strings.Join(relevant, "\n\n"), true
}

func parseChunkMatchID(matchID string) (int64, int, bool) {
	if !strings.HasPrefix(matchID, "p") {
		return 0, 0, false
	}
	parts := strings.Split(matchID, ":c")
	if len(parts) != 2 {
		return 0, 0, false
	}
	pathID, err := strconv.ParseInt(strings.TrimPrefix(parts[0], "p"), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	chunkIndex, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	return pathID, chunkIndex, true
}

func resolveNoteReference(noteViews *model.NoteViews, args model.MCPNoteHTMLParams) *model.NoteView {
	id := args.PID.Value
	if id == 0 {
		id = args.NoteID.Value
	}
	if id != 0 {
		if note := noteViews.GetByPathID(id); note != nil {
			return note
		}
		// Models routinely replay a stale or foreign id as pid alongside a
		// valid path — a pid miss must not eclipse the other references.
	}
	if args.Path != "" {
		if note := noteViews.PathMap[args.Path]; note != nil {
			return note
		}
		if note := noteByLoosePath(noteViews, args.Path); note != nil {
			return note
		}
	}
	if args.Href != "" {
		if note := noteViews.GetByPath(normalizeHref(args.Href)); note != nil {
			return note
		}
	}
	// A match_id like "p12:c0" carries the note id — search results hand it
	// back as the primary pointer, so it must resolve on its own.
	if pathID, _, ok := parseChunkMatchID(args.MatchID); ok {
		return noteViews.GetByPathID(pathID)
	}
	return nil
}

// noteByLoosePath finds the one note whose path matches when both are folded the
// way models misspell paths they guessed rather than copied: case, "_" or a
// space for "-", a leading "/", a missing ".md". Two notes folding to the same
// path match neither, so a guess never picks between them.
func noteByLoosePath(noteViews *model.NoteViews, path string) *model.NoteView {
	want := loosePath(path)
	var found *model.NoteView
	for candidate, note := range noteViews.PathMap {
		if loosePath(candidate) != want {
			continue
		}
		if found != nil && found != note {
			return nil
		}
		found = note
	}
	return found
}

func loosePath(path string) string {
	folded := strings.TrimSuffix(strings.TrimPrefix(model.NormalizeName(path), "/"), ".md")
	return strings.NewReplacer("_", "-", " ", "-").Replace(folded)
}

// normalizeHref reduces an absolute URL (the url field of search results) to
// its path component so it resolves like a relative href.
func normalizeHref(href string) string {
	if !strings.Contains(href, "://") {
		return href
	}
	u, err := url.Parse(href)
	if err != nil || u.Path == "" {
		return href
	}
	return u.Path
}

func handleDynamicMethod(ctx context.Context, env Env, id any, methodName string) Response {
	log := logger.WithPrefix(env.Logger(), "mcp:handleDynamicMethod")

	for _, note := range env.LatestNoteViews().List {
		if note.MCPMethod != methodName {
			continue
		}
		ok, err := canReadMCPNote(ctx, env, note)
		if err != nil {
			log.Error("dynamic method access check failed", "error", err, "method", methodName)
			return errorResponse(id, ErrCodeInternal, "Access check failed: "+err.Error())
		}
		if !ok {
			log.Warn("dynamic method access denied", "method", methodName, "note_path", note.Path)
			return errorResponse(id, ErrCodeMethodNotFound, "Method not found: "+methodName)
		}
		content := string(note.Content)
		content = stripFrontmatter(content)
		log.Debug("dynamic method executed", "method", methodName, "note_path", note.Path)
		return successResponse(id, textToolResult(content))
	}

	log.Warn("dynamic method not found", "method", methodName)
	return errorResponse(id, ErrCodeMethodNotFound, "Method not found: "+methodName)
}

func stripFrontmatter(content string) string {
	// Check for frontmatter start (support both \n and \r\n)
	if !strings.HasPrefix(content, "---\n") && !strings.HasPrefix(content, "---\r\n") {
		return content
	}

	// Determine line ending and skip opening "---"
	start := 4 // "---\n"
	if strings.HasPrefix(content, "---\r\n") {
		start = 5 // "---\r\n"
	}

	if len(content) <= start {
		return content
	}

	// Find closing "---" at the start of a line
	remaining := content[start:]
	idx := strings.Index(remaining, "\n---")
	if idx == -1 {
		idx = strings.Index(remaining, "\r\n---")
		if idx == -1 {
			return content
		}
		// Skip past "\r\n---"
		result := remaining[idx+5:]
		// Check if there's a newline after closing ---
		if strings.HasPrefix(result, "\n") {
			result = result[1:]
		} else if strings.HasPrefix(result, "\r\n") {
			result = result[2:]
		}
		return strings.TrimLeft(result, "\r\n")
	}

	// Skip past "\n---"
	result := remaining[idx+4:]
	// Check if there's a newline after closing ---
	if strings.HasPrefix(result, "\n") {
		result = result[1:]
	} else if strings.HasPrefix(result, "\r\n") {
		result = result[2:]
	}

	return strings.TrimLeft(result, "\r\n")
}

func errorResponse(id any, code int, message string) Response {
	return Response{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &Error{Code: code, Message: message},
	}
}
