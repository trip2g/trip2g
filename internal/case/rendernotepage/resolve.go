package rendernotepage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"trip2g/internal/appreq"
	"trip2g/internal/case/renderlayout"
	"trip2g/internal/case/runnotequery"
	"trip2g/internal/case/vieweroffers"
	"trip2g/internal/db"
	"trip2g/internal/embedguard"
	"trip2g/internal/features"
	"trip2g/internal/logger"
	"trip2g/internal/model"
	"trip2g/internal/pagecache"
	"trip2g/internal/templateviews"
	"trip2g/internal/usertoken"
)

type Env interface {
	renderlayout.Env

	Layouts() *model.Layouts

	Features() features.Features
	Logger() logger.Logger
	PublicURL() string
	Insecure() bool
	LatestNoteViews() *model.NoteViews
	LatestNoteChunks() []model.NoteChunk
	LiveNoteViews() *model.NoteViews
	InsertUserNoteView(ctx context.Context, params db.InsertUserNoteViewParams) error
	UpsertUserNoteDailyView(
		ctx context.Context,
		params db.UpsertUserNoteDailyViewParams,
	) (int64, error)
	IncreaseUserNoteViewCount(ctx context.Context, userID int64) error
	ListActiveUserSubgraphs(ctx context.Context, userID int64) ([]string, error)
	RecordUserNoteView(
		ctx context.Context,
		userID int64,
		note *model.NoteView,
		referrerVersionID *int64,
	)
	LastUserNoteView(
		ctx context.Context,
		arg db.LastUserNoteViewParams,
	) (db.LastUserNoteViewRow, error)
	SiteConfig(ctx context.Context) model.SiteConfig
	SiteTitleTemplate() string
	CanReadNote(ctx context.Context, note *model.NoteView) (bool, error)
	vieweroffers.NoteOffersEnv
	runnotequery.Env
	GetTelegramChatName(ctx context.Context, telegramChatID int64) (string, error)
	GetTelegramPostLinksByNoteVersionID(
		ctx context.Context,
		arg db.GetTelegramPostLinksByNoteVersionIDParams,
	) ([]db.GetTelegramPostLinksByNoteVersionIDRow, error)
	// AssetURL returns the cache-busting URL for an embedded asset path, used to
	// build conditional per-note widget script tags (chart.js, mermaid.js).
	AssetURL(path string) string
	// NoteVersionEditor loads who pushed the given note version, used to attach
	// the admin-only "last edited by" lazy resolver onto the template note.
	NoteVersionEditor(ctx context.Context, versionID int64) (*templateviews.NoteEditor, error)

	// ConfigEpoch is a monotonic counter bumped on every site-config change; it
	// is part of the anonymous page-cache key so config changes invalidate it.
	ConfigEpoch() uint64
	// CachedPage returns pre-gzipped bytes previously stored for key, if fresh.
	CachedPage(key pagecache.Key) ([]byte, bool)
	// StoreCachedPage records pre-gzipped response bytes for key.
	StoreCachedPage(key pagecache.Key, gz []byte)

	// ReaderMovesActive reports whether anyone watches the live movement
	// stream. Checked before any per-move work so an idle instance pays
	// nothing (not even the referrer lookup).
	ReaderMovesActive() bool
	// PublishReaderMove emits an ephemeral reader movement event (movebus).
	// viewerID never leaves the process — the bus replaces it with an
	// anonymous hourly-rotated session key.
	PublishReaderMove(fromPathID *int64, toPathID int64, viewerID string)
}

type Request struct {
	Path string

	Version string

	Referrer string

	Host string

	UserToken *usertoken.Data
}

type Response struct {
	Title string
	Note  *model.NoteView
	Notes *model.NoteViews

	NoteView *templateviews.Note

	// add NoteView...

	NoteSubgraphs []string
	UserSubgraphs []string

	UserToken *usertoken.Data
	UserRole  string
	Time      int

	DefaultVersion string

	ViewedAt *time.Time

	Config struct {
		ShowDraftVersions bool
		DefaultLayout     string
	}

	OnboardingMode bool

	// WithoutTrailingSlash is set when the requested path ends with "/", no
	// note is served there, and a note is served at the same path without it.
	WithoutTrailingSlash string

	TelegramLinks []model.TelegramPostLink

	// domainHost is the normalized custom domain host for this request.
	// Empty string for main domain requests.
	// Used by NoteHTML() to select domain-specific rendered HTML.
	domainHost string

	// viewer strips the embedded notes the requester cannot read from every
	// note HTML this response hands out. nil strips every embedded note.
	viewer *embedguard.Viewer
}

func (r *Response) NoteSubgraphsJSON() string {
	raw, err := json.Marshal(r.Note.SubgraphNames)
	if err != nil {
		return "null"
	}

	return string(raw)
}

// NoteHTML returns the note's HTML as served on the request's host.
func (r *Response) NoteHTML() template.HTML {
	if r.Note == nil {
		return ""
	}
	stripped := r.viewer.Strip(string(r.Note.HTMLForHost(r.domainHost)))

	return template.HTML(stripped) //nolint:gosec // the note's own HTML minus what the viewer cannot read
}

// SidebarHTML returns domain-aware HTML for a sidebar note.
func (r *Response) SidebarHTML(sidebar *model.NoteView) template.HTML {
	if sidebar == nil {
		return ""
	}
	stripped := r.viewer.Strip(string(sidebar.HTMLForHost(r.domainHost)))

	return template.HTML(stripped) //nolint:gosec // the note's own HTML minus what the viewer cannot read
}

// ErrNotFound also answers for a note the viewer may not read and nobody
// sells: such a note does not exist for that viewer, title included.
var ErrNotFound = errors.New("page not found")

const (
	versionLive   = "live"
	versionLatest = "latest"
)

type PaywallError struct {
	Message string
}

func (e *PaywallError) Error() string {
	return fmt.Sprintf("paywall: %s", e.Message)
}

// SigninWallError answers a guest on a note any signed-in reader may read. It
// carries nothing of the note: the wall shows only the sign-in form.
type SigninWallError struct{}

func (e *SigninWallError) Error() string {
	return "sign in required"
}

var systemRE = regexp.MustCompile(`\/_`)

func Resolve(ctx context.Context, env Env, request Request) (*Response, error) {
	var notes *model.NoteViews

	response := Response{
		DefaultVersion: versionLive,
		UserRole:       "guest",
	}

	response.UserToken = request.UserToken

	isAdmin := request.UserToken.IsAdmin()

	siteConfig := env.SiteConfig(ctx)
	response.Config.ShowDraftVersions = siteConfig.ShowDraftVersions
	response.Config.DefaultLayout = siteConfig.DefaultLayout

	// Default: everyone sees live (or latest if ShowDraftVersions is on).
	// Admin can explicitly switch via ?version=latest or ?version=live.
	isLatest := siteConfig.ShowDraftVersions

	if isAdmin && request.Version != "" {
		isLatest = request.Version == versionLatest
	}

	if siteConfig.ShowDraftVersions {
		response.DefaultVersion = versionLatest
	}

	if isLatest {
		notes = env.LatestNoteViews()
	} else {
		notes = env.LiveNoteViews()
	}

	path := request.Path

	if systemRE.MatchString(path) {
		return &response, ErrNotFound
	}

	// Show onboarding page if there are no notes at all.
	if len(env.LatestNoteViews().Map) == 0 {
		response.OnboardingMode = true
		return &response, nil
	}

	// Only resolve publicURL when host is present (avoids unnecessary call for main-domain requests).
	var publicURL string
	if request.Host != "" {
		publicURL = env.PublicURL()
	}
	note := resolveNote(notes, request.Host, path, publicURL)
	if note == nil {
		if path == "/" {
			// Root URL with no index note: render default magazine layout.
			response.Notes = notes
			response.Time = int(time.Now().Unix())
			return &response, nil
		}

		withoutSlash, err := servedWithoutTrailingSlash(ctx, env, request, notes, publicURL)
		if err != nil {
			return &response, err
		}

		response.WithoutTrailingSlash = withoutSlash
		return &response, ErrNotFound
	}

	// Set domain context for domain-aware HTML rendering.
	normalizedHost := model.NormalizeDomain(request.Host)
	mainHost := model.NormalizeDomain(model.ExtractHost(publicURL))
	if normalizedHost != mainHost && normalizedHost != "" && notes.IsCustomDomain(normalizedHost) {
		response.domainHost = normalizedHost
	}

	// TODO: extract subgraphs
	// TODO: hide all _* pages (system)
	// TODO: add hideSidebar logic

	hasAccess, err := canSee(ctx, env, request, note)
	if err != nil {
		return &response, err
	}

	response.Title = formatTitle(note.Title, env.SiteTitleTemplate())
	response.Note = note
	response.Notes = notes
	response.Time = int(time.Now().Unix())
	response.viewer = embedguard.NewViewer(ctx, env, notes).WithOpenPartials()
	response.NoteView = templateviews.WithGuard(
		templateviews.NewNoteWithDomain(note, response.domainHost),
		response.viewer.Strip,
	)

	// Filter out internal inlinks (keys starting with _) without mutating the
	// shared cached note — concurrent requests share the same note object.
	if note.InLinks != nil {
		filtered := make(map[string]struct{}, len(note.InLinks))
		for key := range note.InLinks {
			if len(key) <= 1 || key[1] != '_' {
				filtered[key] = struct{}{}
			}
		}
		noteCopy := *note
		noteCopy.InLinks = filtered
		note = &noteCopy
	}

	if request.UserToken != nil {
		response.UserRole = request.UserToken.Role

		err = handleUserToken(
			ctx,
			env,
			request.UserToken,
			&response,
			note,
			notes,
			request.Referrer,
		)
		if err != nil {
			return &response, err
		}
	}

	if !hasAccess {
		if request.UserToken == nil {
			return &response, &PaywallError{Message: "Need auth"}
		}

		return &response, &PaywallError{Message: "Need subscription"}
	}

	response.TelegramLinks = resolveTelegramLinks(ctx, env, note)

	return &response, nil
}

// canRead reports whether the viewer may read note. A scoped token carries no
// session; its read patterns, checked by CanReadNote, are the whole answer.
func canRead(ctx context.Context, env Env, request Request, note *model.NoteView) (bool, error) {
	if request.UserToken == nil && !appreq.Scoped(ctx) && !note.IsAnonymouslyReadable() {
		return false, nil
	}

	hasAccess, err := env.CanReadNote(ctx, note)
	if err != nil {
		return false, fmt.Errorf("failed to check note access: %w", err)
	}

	return hasAccess, nil
}

// onSale reports whether an active offer sells access to note, which is what
// earns a note the viewer may not read its paywall page.
func onSale(ctx context.Context, env Env, note *model.NoteView) (bool, error) {
	offers, err := vieweroffers.NoteOffers(ctx, env, note)
	if err != nil {
		return false, fmt.Errorf("failed to list note offers: %w", err)
	}

	return len(offers) > 0, nil
}

// canSee reports whether the viewer may read note. It answers
// SigninWallError when a guest only has to sign in to read it, and ErrNotFound
// when the viewer may neither read it nor buy it.
func canSee(ctx context.Context, env Env, request Request, note *model.NoteView) (bool, error) {
	hasAccess, err := canRead(ctx, env, request, note)
	if err != nil || hasAccess {
		return hasAccess, err
	}

	if request.UserToken == nil && !appreq.Scoped(ctx) && note.RequiresSignin() {
		return false, &SigninWallError{}
	}

	sold, err := onSale(ctx, env, note)
	if err != nil {
		return false, err
	}

	if !sold {
		return false, ErrNotFound
	}

	return false, nil
}

// servedWithoutTrailingSlash names the path without its trailing slash when
// the viewer may see the note served there, and "" otherwise.
func servedWithoutTrailingSlash(
	ctx context.Context,
	env Env,
	request Request,
	notes *model.NoteViews,
	publicURL string,
) (string, error) {
	trimmed := strings.TrimSuffix(request.Path, "/")
	if trimmed == request.Path {
		return "", nil
	}

	note := resolveNote(notes, request.Host, trimmed, publicURL)
	if note == nil {
		return "", nil
	}

	_, err := canSee(ctx, env, request, note)
	var signinWallErr *SigninWallError
	if err == nil || errors.As(err, &signinWallErr) {
		return trimmed, nil
	}
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}

	return "", err
}

func resolveTelegramLinks(ctx context.Context, env Env, note *model.NoteView) []model.TelegramPostLink {
	var links []model.TelegramPostLink

	// Fetch Telegram post links for this note (DB query, not cached).
	if note.VersionID > 0 {
		rows, telegramErr := env.GetTelegramPostLinksByNoteVersionID(
			ctx,
			db.GetTelegramPostLinksByNoteVersionIDParams{
				ID:   note.VersionID,
				ID_2: note.VersionID,
			},
		)
		if telegramErr == nil {
			for _, row := range rows {
				chatID := model.NormalizeTelegramChatID(row.TelegramChatID)
				url := fmt.Sprintf("https://t.me/c/%d/%d", chatID, row.MessageID)

				username, nameErr := env.GetTelegramChatName(ctx, row.TelegramChatID)
				if nameErr == nil && username != "" {
					url = fmt.Sprintf("https://t.me/%s/%d", username, row.MessageID)
				}

				links = append(links, model.TelegramPostLink{
					ChatTitle: row.ChatTitle,
					URL:       url,
				})
			}
		}
	}

	// Fallback: frontmatter telegram_publish_message_link (for imported notes).
	if len(links) == 0 {
		if link, ok := note.ExtractTelegramPublishMessageLink(); ok {
			links = append(links, model.TelegramPostLink{
				ChatTitle: model.ExtractChannelFromTelegramLink(link),
				URL:       link,
			})
		}
	}

	return links
}

// handleUserToken processes user token and updates response with user-specific data.
func handleUserToken(
	ctx context.Context,
	env Env,
	userToken *usertoken.Data,
	response *Response,
	note *model.NoteView,
	notes *model.NoteViews,
	referrer string,
) error {
	// Federated (and other ID==0 synthetic) identities have no real user row:
	// skip per-user bookkeeping to avoid bogus "user 0" view records.
	if userToken == nil || userToken.ID == 0 || userToken.Role == usertoken.RoleFederated {
		return nil
	}

	userID := int64(userToken.ID)

	var err error

	response.UserSubgraphs, err = env.ListActiveUserSubgraphs(ctx, userID)
	if err != nil {
		return err
	}

	referrerVersionID := extractReferrerVersionID(referrer, notes)

	// Record user note view asynchronously to avoid blocking the response
	// and prevent SQLite locking issues during concurrent requests
	go func() {
		// Use a background context to avoid cancellation when request completes
		bgCtx := context.Background()
		env.RecordUserNoteView(bgCtx, userID, note, referrerVersionID)
	}()

	// Ephemeral realtime movement event for the admin graph. Guarded on the
	// subscriber count first: with nobody watching this whole block is one
	// boolean check.
	if env.ReaderMovesActive() {
		var fromPathID *int64
		if referrerNote := findReferrerNote(referrer, notes); referrerNote != nil {
			fromPathID = &referrerNote.PathID
		}
		env.PublishReaderMove(fromPathID, note.PathID, strconv.FormatInt(userID, 10))
	}

	lastViewParams := db.LastUserNoteViewParams{
		UserID: userID,
		PathID: note.PathID,
	}

	lastView, err := env.LastUserNoteView(ctx, lastViewParams)
	if err != nil {
		if !db.IsNoFound(err) {
			return fmt.Errorf("failed to get last user note view: %w", err)
		}
	} else {
		response.ViewedAt = &lastView.CreatedAt
	}

	return nil
}

// extractReferrerVersionID tries to find the version ID from a referrer URL.
func extractReferrerVersionID(referrer string, notes *model.NoteViews) *int64 {
	referrerNote := findReferrerNote(referrer, notes)
	if referrerNote == nil {
		return nil
	}

	return &referrerNote.VersionID
}

// findReferrerNote resolves the note a referrer URL points at, or nil.
func findReferrerNote(referrer string, notes *model.NoteViews) *model.NoteView {
	if referrer == "" {
		return nil
	}

	// Parse the referrer URL
	u, err := url.Parse(referrer)
	if err != nil {
		return nil
	}

	// Extract the path from the referrer
	referrerPath := u.Path
	if referrerPath == "" {
		return nil
	}

	// Clean up path (remove trailing slash, etc.)
	referrerPath = strings.TrimSuffix(referrerPath, "/")
	if referrerPath == "" {
		referrerPath = "/"
	}

	return notes.GetByPath(referrerPath)
}

// formatTitle applies the site title template to the note title.
// Template must contain %s which will be replaced with the note title.
func formatTitle(noteTitle, template string) string {
	return fmt.Sprintf(template, noteTitle)
}

// resolveNote looks up a note using domain-aware routing.
//
// Known custom domain: only notes with an explicit route for that domain are served.
// No fallback to the global permalink map — isolation is strict.
//
// Main domain or unknown host: checks RouteMap[""] alias routes first, then nv.Map
// (permalink-based lookup). Unknown hosts (e.g. localhost in dev/tests) are treated
// as the main domain because they have no entries in RouteMap.
func resolveNote(notes *model.NoteViews, host, path, publicURL string) *model.NoteView {
	normalizedHost := model.NormalizeDomain(host)
	mainHost := model.NormalizeDomain(model.ExtractHost(publicURL))

	isKnownCustomDomain := normalizedHost != mainHost && normalizedHost != "" &&
		notes.IsCustomDomain(normalizedHost)

	if isKnownCustomDomain {
		// Known custom domain: only serve notes with an explicit route for this domain.
		// No fallthrough to nv.Map — notes without an explicit route return nil (404).
		return notes.GetByRoute(normalizedHost, path)
	}

	// Main domain or unknown host: check RouteMap[""] first (alias routes), then nv.Map.
	if note := notes.GetByRoute("", path); note != nil {
		return note
	}

	// Fallback: permalink-based lookup (main domain only).
	return notes.GetByPath(path)
}
