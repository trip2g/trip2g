package canreadnote

import (
	"context"

	"trip2g/internal/model"
)

type ResolveWithSubgraphsEnv interface{}

func ResolveWithSubgraphs(_ context.Context, _ ResolveWithSubgraphsEnv, note *model.NoteView, allowed []string) (bool, error) {
	return CanReadWithSubgraphs(note, allowed), nil
}

func CanReadWithSubgraphs(note *model.NoteView, allowed []string) bool {
	return note.IsAnonymouslyReadable() || len(allowed) > 0 && subgraphsGrant(note, allowed)
}
