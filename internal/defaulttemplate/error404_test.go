package defaulttemplate

import (
	"net/http"
	"testing"

	"trip2g/internal/usertoken"

	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func TestWriteNotFound(t *testing.T) {
	ctx := &fasthttp.RequestCtx{}
	WriteNotFound(ctx, stubEnv{}, &usertoken.Data{ID: 1, Role: "reader"})

	require.Equal(t, http.StatusNotFound, ctx.Response.StatusCode())
	require.Contains(t, string(ctx.Response.Header.ContentType()), "text/html")
	body := string(ctx.Response.Body())
	require.Contains(t, body, `<h1 class="notfound__title">Page not found</h1>`)
	require.Contains(t, body, "The link is wrong, the page was removed, or your account has no access to it.")
	require.Contains(t, body, `<a class="notfound__home" href="/">← Home</a>`)
	require.NotContains(t, body, `id="signinwall"`)
}

func TestWriteNotFound_AsksAGuestToSignIn(t *testing.T) {
	ctx := &fasthttp.RequestCtx{}
	WriteNotFound(ctx, stubEnv{}, nil)

	require.Equal(t, http.StatusNotFound, ctx.Response.StatusCode())
	body := string(ctx.Response.Body())
	require.Contains(t, body, `<h1 class="notfound__title">Sign in to get access</h1>`)
	require.Contains(t, body, `<div id="signinwall" class="notfound__signin" mol_view_root="$trip2g_user_signinwall"></div>`)
	require.Contains(t, body, `Or this page doesn&#39;t exist. <a href="/">Go to the home page</a>`)
	require.NotContains(t, body, "notfound__code")
}

func TestWriteNotFound_SpeaksTheVisitorsLanguage(t *testing.T) {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetCookie(langCookieName, "ru")
	WriteNotFound(ctx, stubEnv{}, nil)

	body := string(ctx.Response.Body())
	require.Contains(t, body, "<title>Страница не найдена")
	require.Contains(t, body, `<h1 class="notfound__title">Войдите, чтобы получить доступ</h1>`)
	require.Contains(t, body, `Или такой страницы нет. <a href="/">Перейти на главную</a>`)
	require.NotContains(t, body, "Page not found")
}

func TestWriteNotFound_PassesEditorBundle(t *testing.T) {
	ctx := &fasthttp.RequestCtx{}
	WriteNotFound(ctx, stubEnv{}, nil)

	body := string(ctx.Response.Body())
	require.Contains(t, body, `editor_js_url: "/assets/ui/editor/pane/-/web.js?h=e1",`)
	require.Contains(t, body, `editor_locale_hashes: {"ru":"r1",},`)
	require.NotContains(t, body, `<script src="/assets/ui/editor/pane/-/web.js`, "the editor bundle loads only inside the editor frame")
}
