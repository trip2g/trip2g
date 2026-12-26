package canreadnote

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"trip2g/internal/appreq"
	"trip2g/internal/model"
)

// Reader answers Resolve for one viewer over many notes.
type Reader func(note *model.NoteView) bool

// Class names what a Reader admits: two readers of the same Class read the
// same notes, so a result built from one serves the other.
type Class string

// NewReader looks the viewer up once, so checking a whole vault costs one
// subgraph lookup instead of one per note.
func NewReader(ctx context.Context, env Env) (Reader, Class, error) {
	if appreq.Scoped(ctx) {
		patterns := appreq.WebhookReadPatterns(ctx)
		return func(note *model.NoteView) bool {
			return scopedGrant(note, patterns)
		}, Class("scoped:" + classList(patterns)), nil
	}
	allowed, federated := env.CurrentFederatedScope(ctx)
	if federated {
		return func(note *model.NoteView) bool {
			return federatedGrant(note, allowed)
		}, Class("federated:" + classList(allowed)), nil
	}

	userToken, err := env.CurrentUserToken(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get current user token: %w", err)
	}

	if userToken.IsAdmin() {
		return func(*model.NoteView) bool {
			return true
		}, "admin", nil
	}

	if userToken == nil {
		return (*model.NoteView).IsAnonymouslyReadable, "guest", nil
	}

	userSubgraphs, err := env.ListActiveUserSubgraphs(ctx, int64(userToken.ID))
	if err != nil {
		return nil, "", fmt.Errorf("failed to list user subgraphs: %w", err)
	}

	return func(note *model.NoteView) bool {
		if strings.HasSuffix(note.Path, ".html") {
			return false
		}
		return note.IsAnonymouslyReadable() || subgraphsGrant(note, userSubgraphs)
	}, Class("user:" + classList(userSubgraphs)), nil
}

// classList is names as a set: sorted, without repeats.
func classList(names []string) string {
	sorted := slices.Compact(slices.Sorted(slices.Values(names)))
	return strings.Join(sorted, "\n")
}
