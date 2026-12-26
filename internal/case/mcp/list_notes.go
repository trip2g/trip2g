package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yuin/goldmark/ast"
	"go.abhg.dev/goldmark/wikilink"
	"golang.org/x/net/html"

	"trip2g/internal/case/canreadnote"
	"trip2g/internal/embedguard"
	"trip2g/internal/model"
)

const (
	defaultListLimit = 50
	maxListLimit     = 200
	maxPreviewRunes  = 240
)

type ListNotesPayload struct {
	Notes      []ListedNote `json:"notes"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

type ListedNote struct {
	NoteID    int64     `json:"note_id"`
	NotePath  string    `json:"note_path"`
	Title     string    `json:"title"`
	Preview   string    `json:"preview"`
	UpdatedAt time.Time `json:"updated_at"`
	VersionID int64     `json:"version_id"`
	URL       string    `json:"url"`
	Href      string    `json:"href,omitempty"`
	KBID      string    `json:"kb_id,omitempty"`
	OpenURL   string    `json:"open_url,omitempty"`
}

type listRequest struct {
	model.MCPListNotesParams
	after listPosition
}

func listNotesParams(raw json.RawMessage, id any) (listRequest, *Response) {
	var args listRequest
	args.Limit = defaultListLimit
	if len(raw) == 0 {
		return args, nil
	}
	var fields map[string]json.RawMessage
	err := json.Unmarshal(raw, &fields)
	if err != nil || fields == nil {
		resp := errorResponse(id, ErrCodeInvalidParams, "list_notes expects an object")
		return args, &resp
	}
	for name, value := range fields {
		if string(value) == "null" || name == "cursor" && string(value) == `""` {
			resp := errorResponse(id, ErrCodeInvalidParams, "invalid "+name)
			return args, &resp
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(&args)
	if err != nil {
		resp := errorResponse(id, ErrCodeInvalidParams, "Invalid list_notes arguments: "+err.Error())
		return args, &resp
	}
	if args.Limit < 1 || args.Limit > maxListLimit {
		resp := errorResponse(id, ErrCodeInvalidParams, "limit must be between 1 and 200")
		return args, &resp
	}
	if args.UpdatedSince != nil && args.UpdatedBefore != nil && !args.UpdatedSince.Before(*args.UpdatedBefore) {
		resp := errorResponse(id, ErrCodeInvalidParams, "updated_since must precede updated_before")
		return args, &resp
	}
	if args.Cursor != "" {
		var ok bool
		args.after, ok = decodeListPosition(args.Cursor)
		if !ok {
			resp := errorResponse(id, ErrCodeInvalidParams, "invalid cursor")
			return args, &resp
		}
	}
	return args, nil
}

type listPosition struct {
	updatedAt time.Time
	noteID    int64
}

func (p listPosition) encode() string {
	value := p.updatedAt.UTC().Format(time.RFC3339Nano) + "|" + strconv.FormatInt(p.noteID, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

func decodeListPosition(cursor string) (listPosition, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return listPosition{}, false
	}
	stamp, key, _ := strings.Cut(string(decoded), "|")
	updatedAt, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return listPosition{}, false
	}
	noteID, err := strconv.ParseInt(key, 10, 64)
	if err != nil || noteID <= 0 {
		return listPosition{}, false
	}
	p := listPosition{updatedAt, noteID}
	return p, p.encode() == cursor
}

func compareListNotes(a, b *model.NoteView) int {
	return cmp.Or(b.VersionCreatedAt.Compare(a.VersionCreatedAt), cmp.Compare(b.PathID, a.PathID))
}

func listCandidates(views *model.NoteViews, args listRequest) []*model.NoteView {
	after := args.after
	var candidates []*model.NoteView
	for _, note := range views.List {
		if !searchableMCPNote(note) || note.Ast() == nil || !strings.HasPrefix(note.Path, args.PathPrefix) {
			continue
		}
		stamp := note.VersionCreatedAt
		if args.UpdatedSince != nil && stamp.Before(*args.UpdatedSince) {
			continue
		}
		if args.UpdatedBefore != nil && !stamp.Before(*args.UpdatedBefore) {
			continue
		}
		if after.noteID != 0 && (stamp.After(after.updatedAt) || stamp.Equal(after.updatedAt) && note.PathID >= after.noteID) {
			continue
		}
		candidates = append(candidates, note)
	}
	slices.SortFunc(candidates, compareListNotes)
	return candidates
}

func listNoteReader(ctx context.Context, env Env) (func(note *model.NoteView) bool, error) {
	if mcpAPIKeyAuthed(ctx) {
		return func(*model.NoteView) bool {
			return true
		}, nil
	}
	if auth, ok := federationAuthFromContext(ctx); ok {
		return func(note *model.NoteView) bool {
			return canreadnote.CanReadWithSubgraphs(note, auth.AllowedSubgraphs)
		}, nil
	}
	return env.NoteCanRead(ctx)
}

func handleListNotes(ctx context.Context, env Env, id any, raw json.RawMessage) Response {
	args, errResp := listNotesParams(raw, id)
	if errResp != nil {
		return *errResp
	}
	if args.KBID != "" {
		return errorResponse(id, ErrCodeInvalidParams, "use federated_list_notes for a kb_id")
	}
	corpus := env.LiveNoteViews
	if useLatestSearchCorpus(ctx, env) {
		corpus = env.LatestNoteViews
	}
	read, err := listNoteReader(ctx, env)
	if err != nil {
		env.Logger().Error("failed to resolve note reader", "error", err)
		return errorResponse(id, ErrCodeInternal, "Note access check failed")
	}
	views := corpus()
	visible := make([]*model.NoteView, 0, args.Limit)
	var next string
	for _, note := range listCandidates(views, args) {
		if !read(note) {
			continue
		}
		if len(visible) == args.Limit {
			last := visible[args.Limit-1]
			next = listPosition{last.VersionCreatedAt, last.PathID}.encode()
			break
		}
		visible = append(visible, note)
	}
	card := func(i int) ListedNote {
		note := visible[i]
		return ListedNote{
			NoteID: note.PathID, NotePath: note.Path, Title: note.Title, Preview: notePreview(note),
			UpdatedAt: note.VersionCreatedAt.UTC(), VersionID: note.VersionID,
			URL: views.ResolveFullURL(note, env.PublicURL()), Href: note.PermalinkEncoded(),
		}
	}
	return listNotesResponse(id, len(visible), next, card, model.FederationMaxResponseBody)
}

func notePreview(note *model.NoteView) string {
	description, _ := note.SharedFrontmatter()["description"].(string)
	if strings.TrimSpace(description) != "" {
		return previewText(description, false, nil)
	}
	text := embedguard.Strip(string(note.HTML), func(int64) (bool, string) {
		return false, ""
	})
	skipTitle := note.HasH1 && len(note.Headings) > 0 && note.Headings[0].Text == note.Title
	return previewText(text, skipTitle, embeddedLabels(note, text))
}

func embeddedLabels(note *model.NoteView, text string) map[string]bool {
	if !strings.Contains(text, "<a ") {
		return nil
	}
	labels := make(map[string]bool)
	_ = ast.Walk(note.Ast(), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		link, ok := n.(*wikilink.Node)
		if entering && ok && link.Embed {
			labels[string(link.Target)] = true
		}
		return ast.WalkContinue, nil
	})
	return labels
}

func previewText(text string, skipTitle bool, embedded map[string]bool) string {
	z := html.NewTokenizer(strings.NewReader(text))
	preview := make([]rune, 0, maxPreviewRunes)
	var skip string
	var inLink bool
	for len(preview) < maxPreviewRunes {
		switch z.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(string(preview))
		case html.StartTagToken, html.SelfClosingTagToken:
			if skip != "" {
				continue
			}
			name, _ := z.TagName()
			switch string(name) {
			case "a":
				inLink = true
			case "script", "style", "template":
				skip = string(name)
			case "h1":
				if skipTitle {
					skip = "h1"
					skipTitle = false
				}
			case "br", "hr":
				preview = appendPreview(preview, " ")
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if string(name) == skip {
				skip = ""
			}
			switch string(name) {
			case "a":
				inLink = false
			case "h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "li", "td", "th", "blockquote", "pre":
				preview = appendPreview(preview, " ")
			}
		case html.TextToken:
			chunk := string(z.Text())
			if skip == "" && (!inLink || !embedded[chunk]) {
				preview = appendPreview(preview, chunk)
			}
		case html.CommentToken, html.DoctypeToken:
			continue
		}
	}
	return strings.TrimSpace(string(preview))
}

func appendPreview(preview []rune, text string) []rune {
	for _, r := range text {
		if unicode.IsSpace(r) {
			if len(preview) == 0 || preview[len(preview)-1] == ' ' {
				continue
			}
			r = ' '
		}
		preview = append(preview, r)
		if len(preview) == maxPreviewRunes {
			break
		}
	}
	return preview
}

func (item ListedNote) text() string {
	var text strings.Builder
	if item.KBID != "" {
		text.WriteString("kb_id: " + item.KBID + " ")
	}
	fmt.Fprintf(&text, "%s %s (#%d, version_id: %d) %s\n%s\n%s\n",
		item.UpdatedAt.Format(time.RFC3339Nano), item.NotePath, item.NoteID, item.VersionID, item.Title, item.Preview, item.URL)
	if item.OpenURL != "" {
		text.WriteString("open_url: " + item.OpenURL + "\n")
	}
	return text.String()
}

func (page ListNotesPayload) response(id any, count int, body string) Response {
	text := strconv.Itoa(count) + " notes\n" + body
	if page.NextCursor != "" {
		text += "next_cursor: " + page.NextCursor
	}
	return successResponse(id, structuredToolResult(text, page))
}

func listNotesResponse(id any, count int, next string, card func(int) ListedNote, budget int) Response {
	var used int
	page := ListNotesPayload{Notes: make([]ListedNote, 0, count)}
	var body strings.Builder
	for i := range count {
		item := card(i)
		cursor := next
		if i+1 < count {
			cursor = listPosition{item.UpdatedAt, item.NoteID}.encode()
		}
		frame := ListNotesPayload{Notes: []ListedNote{}, NextCursor: cursor}
		envelope, frameErr := json.Marshal(frame.response(id, i+1, "").Result)
		data, itemErr := json.Marshal(item)
		text := item.text()
		escaped, textErr := json.Marshal(text)
		if frameErr != nil || itemErr != nil || textErr != nil {
			return errorResponse(id, ErrCodeInternal, "Cannot encode note listing")
		}
		used += len(data) + len(escaped) - len(`""`)
		if i > 0 {
			used += len(",")
		}
		if used+len(envelope) > budget {
			if i == 0 {
				return errorResponse(id, ErrCodeInternal, "A note does not fit in the 1 MiB list response")
			}
			break
		}
		page.Notes = append(page.Notes, item)
		page.NextCursor = cursor
		body.WriteString(text)
	}
	return page.response(id, len(page.Notes), body.String())
}

// Only an overflowing SDK envelope needs a second pass. Keep its metadata
// and repage the already authorized cards without calling the peer again.
func fitListTransport(id any, wire []byte) rpcAnswer {
	failure := jsonAnswer(errorResponse(id, ErrCodeInternal, "A note does not fit in the 1 MiB list response"))
	if len(failure.body) > model.FederationMaxResponseBody {
		return jsonAnswer(errorResponse(nil, ErrCodeInvalidRequest, "Request ID too large"))
	}
	var envelope struct {
		ID     json.RawMessage            `json:"id"`
		Result map[string]json.RawMessage `json:"result"`
	}
	if json.Unmarshal(wire, &envelope) != nil {
		return failure
	}
	fields := envelope.Result
	var page ListNotesPayload
	if json.Unmarshal(fields["structuredContent"], &page) != nil || len(page.Notes) < 2 {
		return failure
	}
	original, err := json.Marshal(map[string]json.RawMessage{
		"content":           fields["content"],
		"structuredContent": fields["structuredContent"],
	})
	if err != nil {
		return failure
	}
	budget := model.FederationMaxResponseBody - (len(wire) - len(original))
	card := func(i int) ListedNote { return page.Notes[i] }
	resp := listNotesResponse(id, len(page.Notes), page.NextCursor, card, budget)
	if resp.Error != nil {
		return failure
	}
	data, err := json.Marshal(resp.Result)
	if err != nil || json.Unmarshal(data, &fields) != nil {
		return failure
	}
	answer := jsonAnswer(successResponse(envelope.ID, fields))
	if len(answer.body) > model.FederationMaxResponseBody {
		return failure
	}
	return answer
}
