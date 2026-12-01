package federationhandoff

import (
	"errors"
	"fmt"
	"html"
	"net/http"

	"trip2g/internal/appreq"
	"trip2g/internal/case/rendernotepage"
	"trip2g/internal/model"
)

const (
	Path = "/_system/federation/handoff"
	// OpenPath is the link a person is given. It hands the reader over at once:
	// a guest only reads, with the reader's own rights, so a page between the
	// link and the neighbour guarded little and confused people.
	OpenPath = "/_system/federation/open"

	msgRefused = "federation_handoff_refused"
)

// Endpoint answers the KB-note button with a page that posts the signed
// handoff to the peer, the same auto-submitting form HAT links use.
type Endpoint struct{}

func (*Endpoint) Path() string   { return Path }
func (*Endpoint) Method() string { return http.MethodPost }

func (*Endpoint) Handle(req *appreq.Request) (interface{}, error) {
	env := req.Env.(Env)

	err := requireOwnOrigin(env, string(req.Req.Request.Header.Peek("Origin")))
	if err != nil {
		return nil, &appreq.SystemMessageError{Code: http.StatusForbidden, Msg: msgRefused, Err: err}
	}

	handoff, err := Resolve(req.Req, env, string(req.Req.PostArgs().Peek("note")), string(req.Req.PostArgs().Peek("path")))
	if err != nil {
		return nil, refusal(err)
	}

	writeHandoff(req, handoff)
	return nil, nil
}

// requireOwnOrigin refuses a post that a page of another origin made. The
// session cookie is SameSite=Lax, so a sibling site of the same registrable
// domain can post a top-level form with it; the handoff is signed only for a
// post from this site's own pages.
func requireOwnOrigin(env Env, posted string) error {
	own, ownOK := model.SiteOrigin(env.PublicURL())
	from, fromOK := model.SiteOrigin(posted)
	if !ownOK || !fromOK || own != from {
		return fmt.Errorf("%w: posted from %q, this site is %q", ErrRefused, posted, env.PublicURL())
	}
	return nil
}

// GetEndpoint is the open link: it signs the handoff right away.
type GetEndpoint struct{}

func (*GetEndpoint) Path() string   { return OpenPath }
func (*GetEndpoint) Method() string { return http.MethodGet }

func (*GetEndpoint) Handle(req *appreq.Request) (interface{}, error) {
	env := req.Env.(Env)
	notePath := string(req.Req.QueryArgs().Peek("note"))

	handoff, err := Resolve(req.Req, env, notePath, string(req.Req.QueryArgs().Peek("path")))
	if errors.Is(err, ErrAnonymous) {
		return nil, signInFirst(req, env, notePath, err)
	}
	if err != nil {
		return nil, refusal(err)
	}

	writeHandoff(req, handoff)
	return nil, nil
}

// signInFirst answers an anonymous reader with the sign-in wall of the KB-note
// at the open link's own address, so that signing in reloads this same address.
func signInFirst(req *appreq.Request, env Env, notePath string, cause error) error {
	nvs := env.LiveNoteViews()
	if nvs == nil || nvs.PathMap[notePath] == nil {
		return &appreq.SystemMessageError{Code: http.StatusForbidden, Msg: msgRefused, Err: cause}
	}

	return rendernotepage.WriteSigninWall(req, req.Env.(rendernotepage.Env), nvs.PathMap[notePath])
}

// writeHandoff answers with a page that posts the signed handoff to the peer,
// the same auto-submitting form HAT links use.
func writeHandoff(req *appreq.Request, handoff Handoff) {
	req.Req.SetStatusCode(http.StatusOK)
	req.Req.SetContentType("text/html; charset=utf-8")
	req.Req.Response.Header.Set("Cache-Control", "no-store")
	req.Req.Response.Header.Set("Content-Security-Policy", "frame-ancestors 'self'")
	// Not no-referrer: under it a browser sends the form's POST with Origin:
	// null, and the peer accepts the handoff only from this site's origin.
	req.Req.Response.Header.Set("Referrer-Policy", "strict-origin")
	req.Req.SetBodyString(`<!doctype html>
<html><head><meta charset="utf-8"><title>…</title></head>
<body>
<form id="handoff" method="post" action="` + html.EscapeString(handoff.Action) + `">
<input type="hidden" name="token" value="` + html.EscapeString(handoff.Token) + `">
<input type="hidden" name="path" value="` + html.EscapeString(handoff.Path) + `">
<noscript><button type="submit">Continue</button></noscript>
</form>
<script>document.getElementById("handoff").submit()</script>
</body></html>`)
}

func refusal(err error) error {
	code := http.StatusInternalServerError
	if errors.Is(err, ErrRefused) {
		code = http.StatusForbidden
	}
	return &appreq.SystemMessageError{Code: code, Msg: msgRefused, Err: err}
}
