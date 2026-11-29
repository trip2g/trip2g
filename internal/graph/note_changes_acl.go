package graph

import (
	"context"
	"errors"
	"fmt"
	"html/template"

	"trip2g/internal/appreq"
	"trip2g/internal/case/checkapikey"
	"trip2g/internal/logger"
	appmodel "trip2g/internal/model"
	"trip2g/internal/notebus"
)

//go:generate go tool github.com/matryer/moq -out note_changes_acl_mocks_test.go -pkg graph . noteChangesACLEnv noteChangesAuthEnv

// noteChangesACLEnv is the minimal env for per-subscriber ACL filtering of
// note change events.
type noteChangesACLEnv interface {
	CanReadNote(ctx context.Context, note *appmodel.NoteView) (bool, error)
	Logger() logger.Logger
}

// noteChangesAccess is what a noteChanges subscriber is sent.
type noteChangesAccess int

const (
	// noteChangesFirehose: every change, latest versions, no per-note ACL.
	noteChangesFirehose noteChangesAccess = iota
	// noteChangesLatest: latest versions of the notes the subscriber can read.
	noteChangesLatest
	// noteChangesReleased: the versions the site shows readers (live, or
	// latest when the site shows drafts) of the notes the subscriber can read.
	noteChangesReleased
)

// noteChangesViewsEnv picks the NoteViews a subscriber's events are built from.
type noteChangesViewsEnv interface {
	LatestNoteViews() *appmodel.NoteViews
	LiveNoteViews() *appmodel.NoteViews
	SiteConfig(ctx context.Context) appmodel.SiteConfig
}

func noteChangesViews(ctx context.Context, env noteChangesViewsEnv, access noteChangesAccess) *appmodel.NoteViews {
	if seesLiveVersions(ctx, env, access) {
		return env.LiveNoteViews()
	}
	return env.LatestNoteViews()
}

func seesLiveVersions(ctx context.Context, env noteChangesViewsEnv, access noteChangesAccess) bool {
	return access == noteChangesReleased && !env.SiteConfig(ctx).ShowDraftVersions
}

// subscriberNoteViewsEnv is the request env of a noteChanges subscription. Every
// field resolved under an event that looks up other notes (inLinks, the
// embeds stripped from html, url) asks LatestNoteViews, so it answers with the
// versions this subscriber is sent. changedHtmlSelectors diffs the previous
// latest HTML, which only keeps latest history, so a subscriber sent live
// versions gets none.
type subscriberNoteViewsEnv struct {
	Env
	access noteChangesAccess
}

func (e subscriberNoteViewsEnv) LatestNoteViews() *appmodel.NoteViews {
	return noteChangesViews(context.Background(), e.Env, e.access)
}

func (e subscriberNoteViewsEnv) PreviousLatestNoteHTML(pathID int64) (template.HTML, bool) {
	if seesLiveVersions(context.Background(), e.Env, e.access) {
		return "", false
	}
	return e.Env.PreviousLatestNoteHTML(pathID)
}

func scopeRequestNoteViews(ctx context.Context, access noteChangesAccess) error {
	req, err := appreq.FromCtx(ctx)
	if err != nil {
		return fmt.Errorf("failed to get request from context: %w", err)
	}

	env, ok := req.Env.(Env)
	if !ok {
		return errors.New("request env is not of type Env")
	}

	req.Env = subscriberNoteViewsEnv{Env: env, access: access}

	return nil
}

// noteChangesAuthEnv is the env for authorizing a noteChanges subscription.
type noteChangesAuthEnv interface {
	checkapikey.Env
}

// noteChangesAuth authorizes a noteChanges subscription and reports what the
// subscriber is sent.
//
// Credential kinds:
//   - instance X-API-Key (real DB row)  -> noteChangesFirehose
//   - admin session token               -> noteChangesLatest (CanReadNote returns true for admin anyway)
//   - webhook Bearer shortapitoken      -> noteChangesLatest (CanReadNote enforces read_patterns via appreq.Scoped)
//   - personal user session (non-admin) -> noteChangesReleased (CanReadNote scopes by subgraph access)
//   - anonymous                         -> rejected with checkapikey.ErrMissingKey
func noteChangesAuth(ctx context.Context, env noteChangesAuthEnv) (noteChangesAccess, error) {
	apiKey, err := checkapikey.Resolve(ctx, env, "note_changes")
	if err == nil {
		// Only real (DB-backed) instance API keys keep the historical
		// full-firehose contract. Admin bypass and webhook shortapitoken
		// come back as virtual keys with ID 0 and go through per-note ACL.
		if apiKey.ID != 0 {
			return noteChangesFirehose, nil
		}
		return noteChangesLatest, nil
	}
	if !errors.Is(err, checkapikey.ErrMissingKey) {
		return 0, err
	}

	// No API key: accept a signed-in user session (personal token), scoped by
	// per-note ACL on every emitted change.
	token, tokenErr := env.CurrentUserToken(ctx)
	if tokenErr != nil {
		return 0, fmt.Errorf("failed to get current user token: %w", tokenErr)
	}
	if token == nil || token.ID == 0 {
		return 0, err // checkapikey.ErrMissingKey
	}
	return noteChangesReleased, nil
}

// filterChangesByACL returns only the changes whose note in nvs the current
// subscriber is allowed to read (per env.CanReadNote — the same primitive as
// the MCP read path). Fail-closed: a change whose NoteView cannot be resolved
// in nvs (e.g. an already-removed note no longer cached, or a note with no
// released version) or whose ACL check errors is dropped. Always returns a
// fresh slice — the input batch is shared between subscribers and must not be
// mutated.
func filterChangesByACL(ctx context.Context, env noteChangesACLEnv, nvs *appmodel.NoteViews, changes []notebus.Change) []notebus.Change {
	out := make([]notebus.Change, 0, len(changes))
	if nvs == nil {
		return out
	}
	for _, change := range changes {
		nv := nvs.GetByPathID(change.PathID)
		if nv == nil && change.Path != "" {
			nv = nvs.PathMap[change.Path]
		}
		if nv == nil {
			continue
		}
		ok, err := env.CanReadNote(ctx, nv)
		if err != nil {
			env.Logger().Warn("noteChanges: ACL check failed, dropping change", "path", change.Path, "error", err)
			continue
		}
		if ok {
			out = append(out, change)
		}
	}
	return out
}
