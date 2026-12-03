package rendernotepage_test

import (
	"net/http"
	"strings"
	"testing"

	"trip2g/internal/appreq"
	"trip2g/internal/case/rendernotepage"
	"trip2g/internal/usertoken"

	"github.com/stretchr/testify/require"
)

const (
	closedTitle       = "zzclosedtitlezz"
	closedDescription = "zzcloseddescriptionzz"
	closedBody        = "zzclosedbodyzz"
	closedCyrTitle    = "zzclosedcyrtitlezz"
)

func closedVaultFiles() map[string]string {
	return map[string]string{
		"open.md": "---\nfree: true\n---\nopen page\n",
		"closed.md": "---\ntitle: " + closedTitle + "\ndescription: " + closedDescription +
			"\nroute: /closed-alias\n---\n" + closedBody + "\n",
		"закрытая заметка.md": "---\ntitle: " + closedCyrTitle + "\n---\n" + closedBody + "\n",
		"members.md": "---\ntitle: " + closedTitle + "\ndescription: " + closedDescription +
			"\nroute: /members-alias\nsubgraphs: [members]\n---\n" + closedBody + "\n",
	}
}

type closedResponse struct {
	status  int
	body    string
	headers string
}

func requestClosed(t *testing.T, env *EnvMock, path string, token *usertoken.Data) closedResponse {
	t.Helper()

	ctx := newReqCtx(reqOpts{path: path})
	runHandle(t, env, ctx, token)

	return closedResponse{
		status:  ctx.Response.StatusCode(),
		body:    string(body(t, ctx)),
		headers: ctx.Response.Header.String(),
	}
}

func closedNotePaths(t *testing.T, env *EnvMock) []string {
	t.Helper()

	paths := []string{
		"/closed", "/closed/", "/closed-alias", "/closed-alias/",
		"/closed?version=latest",
	}

	for _, note := range env.LiveNoteViews().List {
		if note.Title != closedCyrTitle {
			continue
		}

		paths = append(paths, note.Permalink, note.Permalink+"/", note.PermalinkOriginal)
		for _, variant := range note.AlternatePermalinks {
			paths = append(paths, variant, variant+"/")
		}
	}

	require.Greater(t, len(paths), 6, "the transliterated note must add its path variants")

	return paths
}

func TestClosedNoteAnswersNotFoundWithoutItsTitle(t *testing.T) {
	viewers := []struct {
		name  string
		token *usertoken.Data
	}{
		{name: "guest"},
		{name: "signed in without access", token: memberToken()},
	}

	for _, viewer := range viewers {
		env, _ := embedEnv(t, closedVaultFiles(), nil)
		missing := requestClosed(t, env, "/no-such-note", viewer.token)
		require.Equal(t, http.StatusNotFound, missing.status)

		for _, path := range closedNotePaths(t, env) {
			t.Run(viewer.name+" "+path, func(t *testing.T) {
				got := requestClosed(t, env, path, viewer.token)

				require.Equal(t, http.StatusNotFound, got.status)
				for _, secret := range []string{closedTitle, closedCyrTitle, closedDescription, closedBody} {
					require.NotContains(t, got.body, secret)
					require.NotContains(t, got.headers, secret)
				}
				require.Empty(t, got.headersNamed("Location"))
				require.Empty(t, got.headersNamed("X-Robots-Tag"))
				require.Equal(t, missing.body, got.body, "a closed note looks exactly like a missing one")
			})
		}
	}
}

func TestNotFoundOffersAGuestToSignInAndASignedInReaderNot(t *testing.T) {
	env, _ := embedEnv(t, closedVaultFiles(), nil)

	for _, path := range []string{"/closed", "/no-such-note"} {
		t.Run("guest "+path, func(t *testing.T) {
			got := requestClosed(t, env, path, nil)

			require.Equal(t, http.StatusNotFound, got.status)
			require.Contains(t, got.body, `id="signinwall"`)
			require.Contains(t, got.body, `mol_view_root="$trip2g_user_signinwall"`)
		})

		t.Run("signed in "+path, func(t *testing.T) {
			got := requestClosed(t, env, path, memberToken())

			require.Equal(t, http.StatusNotFound, got.status)
			require.NotContains(t, got.body, `id="signinwall"`)
		})
	}
}

func TestSignInOnlyNoteShowsAGuestTheSignInFormAndNothingOfTheNote(t *testing.T) {
	env, _ := embedEnv(t, closedVaultFiles(), nil)
	for _, subgraph := range env.LiveNoteViews().Subgraphs {
		subgraph.RequireSignin = true
	}
	require.True(t, env.LiveNoteViews().Map["/members"].RequiresSignin())

	requireNothingOfTheNote := func(t *testing.T, got closedResponse) {
		t.Helper()
		for _, secret := range []string{closedTitle, closedDescription, closedBody} {
			require.NotContains(t, got.body, secret)
			require.NotContains(t, got.headers, secret)
		}
	}

	for _, path := range []string{"/members", "/members-alias", "/members?version=latest"} {
		t.Run(path, func(t *testing.T) {
			got := requestClosed(t, env, path, nil)

			require.Equal(t, http.StatusUnauthorized, got.status)
			require.Contains(t, got.body, `id="signinwall"`)
			require.NotContains(t, got.body, `class="content__title"`)
			require.Contains(t, got.body, `<meta name="robots" content="noindex, nofollow">`)
			require.Equal(t, "no-store", got.headersNamed("Cache-Control"))
			requireNothingOfTheNote(t, got)
		})
	}

	for _, path := range []string{"/members/", "/members-alias/"} {
		t.Run(path, func(t *testing.T) {
			got := requestClosed(t, env, path, nil)

			require.Equal(t, http.StatusMovedPermanently, got.status)
			require.Equal(t, strings.TrimSuffix(path, "/"), got.headersNamed("Location"))
			requireNothingOfTheNote(t, got)
		})
	}
}

func TestClosedNoteOnSaleKeepsItsPaywallTeaser(t *testing.T) {
	viewers := []struct {
		name       string
		token      *usertoken.Data
		wantStatus int
	}{
		{name: "guest", wantStatus: http.StatusUnauthorized},
		{name: "signed in without access", token: memberToken(), wantStatus: http.StatusForbidden},
	}

	for _, viewer := range viewers {
		t.Run(viewer.name, func(t *testing.T) {
			env, _ := embedEnv(t, closedVaultFiles(), nil)
			sellAccess(env)

			got := requestClosed(t, env, "/closed", viewer.token)

			require.Equal(t, viewer.wantStatus, got.status)
			require.Contains(t, got.body, "<title>"+closedTitle+"</title>")
			require.Contains(t, got.body, `<h1 class="content__title">`+closedTitle+`</h1>`)
			require.Contains(t, got.body, closedDescription)
			require.Contains(t, got.body, `id="paywall"`)
			require.NotContains(t, got.body, closedBody)

			slash := requestClosed(t, env, "/closed/", viewer.token)
			require.Equal(t, http.StatusMovedPermanently, slash.status)
			require.Equal(t, "/closed", slash.headersNamed("Location"))
		})
	}
}

func TestSigninWallNamesOnlyANoteTheReaderMaySeeOrBuy(t *testing.T) {
	for _, sold := range []bool{false, true} {
		env, _ := embedEnv(t, closedVaultFiles(), nil)
		if sold {
			sellAccess(env)
		}
		note := env.LiveNoteViews().Map["/closed"]
		require.NotNil(t, note)

		ctx := newReqCtx(reqOpts{path: "/closed"})
		req := &appreq.Request{Req: ctx, Env: pageEnv{env}}
		req.SetUserToken(nil)

		err := rendernotepage.WriteSigninWall(req, env, note)
		require.NoError(t, err)

		page := string(body(t, ctx))
		require.Equal(t, http.StatusUnauthorized, ctx.Response.StatusCode())
		require.Contains(t, page, `id="signinwall"`)
		require.NotContains(t, page, closedBody)
		if sold {
			require.Contains(t, page, closedTitle)
		} else {
			require.NotContains(t, page, closedTitle)
			require.NotContains(t, page, closedDescription)
		}
	}
}

func (r closedResponse) headersNamed(name string) string {
	var values []string
	for _, line := range strings.Split(r.headers, "\r\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(key, name) {
			values = append(values, strings.TrimSpace(value))
		}
	}

	return strings.Join(values, ",")
}
