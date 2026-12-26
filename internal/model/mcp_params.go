package model

import "time"

type MCPListNotesParams struct {
	KBID          string     `json:"kb_id,omitempty"`
	PathPrefix    string     `json:"path_prefix,omitempty"`
	UpdatedSince  *time.Time `json:"updated_since,omitempty"`
	UpdatedBefore *time.Time `json:"updated_before,omitempty"`
	Limit         int        `json:"limit,omitempty"`
	Cursor        string     `json:"cursor,omitempty"`
}

// One params type per MCP tool, shared by all three places a tool call passes
// through: the local handler decoding a client's arguments, the hub decoding a
// federated_* call, and the wire format sent to a peer. They used to be three
// parallel struct families, which silently dropped any field one of them was
// missing (limit, detail_limit, toc_path) and disagreed on the type of note_id.
//
// Deliberately kept out of federation.go: easyjson generates over that file,
// and its decoder reports "parse error near offset 11" where encoding/json
// says which field had the wrong type — and these errors are read by models
// correcting their own tool calls.

type MCPSearchParams struct {
	Query       string   `json:"query"`
	KBID        string   `json:"kb_id,omitempty"`
	KBIDs       []string `json:"kb_ids,omitempty"`
	Limit       int      `json:"limit,omitempty"`
	DetailLimit int      `json:"detail_limit,omitempty"`

	// Rerank is the caller's explicit preference for the second-stage
	// cross-encoder; nil means "no preference" and the instance default
	// decides. It rides along through forwarded() on federated_search, so a
	// peer applies it against ITS OWN reranker config — reranking happens
	// where the corpus is, which is the only place the passages exist.
	Rerank *bool `json:"rerank,omitempty"`

	// The agent's optional query variants (see sitesearch.Request). They ride
	// through forwarded() like Rerank; a peer that predates them ignores the
	// unknown keys.
	ShortQuery     string `json:"short_query,omitempty"`
	RephrasedQuery string `json:"rephrased_query,omitempty"`
	ExpectedAnswer string `json:"expected_answer,omitempty"`
}

type MCPSimilarParams struct {
	KBID   string `json:"kb_id,omitempty"`
	PID    PID    `json:"pid,omitzero"`
	NoteID PID    `json:"note_id,omitzero"`
	Path   string `json:"path,omitempty"`
	Href   string `json:"href,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type MCPInstructionsParams struct {
	KBID string `json:"kb_id,omitempty"`
}

type MCPGraphQLParams struct {
	KBID      string         `json:"kb_id,omitempty"`
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

type MCPNoteHTMLParams struct {
	KBID         string   `json:"kb_id,omitempty"`
	PID          PID      `json:"pid,omitzero"`
	NoteID       PID      `json:"note_id,omitzero"`
	Path         string   `json:"path,omitempty"`
	Href         string   `json:"href,omitempty"`
	MatchID      string   `json:"match_id,omitempty"`
	ContextWords int      `json:"context_words,omitempty"`
	TocPath      []string `json:"toc_path,omitempty"`
	// Frontmatter asks for the note's shared frontmatter beside the text.
	Frontmatter bool `json:"frontmatter,omitempty"`
}

type MCPExpandParams struct {
	KBID    string   `json:"kb_id,omitempty"`
	PID     PID      `json:"pid,omitzero"`
	NoteID  PID      `json:"note_id,omitzero"`
	Path    string   `json:"path,omitempty"`
	Href    string   `json:"href,omitempty"`
	TocPath []string `json:"toc_path,omitempty"`
	// First and Last bound the listing to that many of the oldest and newest
	// children. A note whose sections are dated grows one section per day, and
	// after a year the full listing is the bulk of what the caller is trying to
	// avoid reading: the newest few are where the subject stands, the oldest
	// few are how it started, and asking for both leaves out the middle.
	// Together covering everything, they are simply everything.
	First int `json:"first,omitempty"`
	Last  int `json:"last,omitempty"`
	// Frontmatter asks for the note's shared frontmatter on a leaf read.
	Frontmatter bool `json:"frontmatter,omitempty"`
}

// MCPRotateSecretParams carries one federation key replacement. There is no kid
// field on purpose: the pairing being rotated is whichever one signed the call,
// read from the verified JWT. A kid taken from the arguments would let any valid
// peer rotate another pairing's key.
type MCPRotateSecretParams struct {
	SecretHex string `json:"secret_hex"`
}
