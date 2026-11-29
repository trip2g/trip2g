package renderpreview

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"

	"trip2g/internal/appreq"
	"trip2g/internal/db"
	"trip2g/internal/shortapitoken"
	"trip2g/internal/usertoken"
)

const endpointSecret = "renderpreview-endpoint-secret"

type endpointTestEnv struct {
	endpointEnv
	buffer *PreviewBuffer
}

func (e *endpointTestEnv) PreviewBuffer() *PreviewBuffer { return e.buffer }
func (e *endpointTestEnv) ShortAPITokenSecret() string   { return endpointSecret }
func (e *endpointTestEnv) CurrentUserToken(ctx context.Context) (*usertoken.Data, error) {
	req, err := appreq.FromCtx(ctx)
	if err != nil {
		return nil, err
	}
	return req.UserToken()
}

//nolint:staticcheck // name fixed by the checkapikey.Env interface
func (e *endpointTestEnv) ApiKeyByValue(_ context.Context, value string) (db.ApiKey, error) {
	hash := sha256.Sum256([]byte("instance-key"))
	if value == hex.EncodeToString(hash[:]) {
		return db.ApiKey{ID: 7, Value: value}, nil
	}
	return db.ApiKey{}, sql.ErrNoRows
}

func (e *endpointTestEnv) InsertAPIKeyLog(context.Context, db.InsertAPIKeyLogParams) error {
	return nil
}
func (e *endpointTestEnv) UpsertAPIKeyLogAction(context.Context, string) error { return nil }
func (e *endpointTestEnv) UpsertAPIKeyLogIP(context.Context, string) error     { return nil }

type endpointCaller struct {
	name   string
	header func(*fasthttp.RequestHeader)
	admin  bool
}

func scopedTokenHeader(t *testing.T) func(*fasthttp.RequestHeader) {
	t.Helper()
	token, err := shortapitoken.Sign(shortapitoken.Data{ReadPatterns: []string{"boards/**"}}, endpointSecret, time.Hour)
	require.NoError(t, err)
	return func(h *fasthttp.RequestHeader) { h.Set("Authorization", "Bearer "+token) }
}

func endpointRequest(env *endpointTestEnv, method, uri string, caller endpointCaller, body string) *appreq.Request {
	fctx := &fasthttp.RequestCtx{}
	fctx.Request.Header.SetMethod(method)
	fctx.Request.SetRequestURI(uri)
	fctx.Request.SetBodyString(body)
	if caller.header != nil {
		caller.header(&fctx.Request.Header)
	}

	req := &appreq.Request{Req: fctx, Env: env}
	if caller.admin {
		req.SetUserToken(&usertoken.Data{ID: 1, Role: "admin"})
	} else {
		req.SetUserToken(nil)
	}
	req.StoreInContext()
	return req
}

func TestRenderLayoutEndpointsNeedAnAdminOrAnInstanceKey(t *testing.T) {
	callers := []struct {
		caller  endpointCaller
		allowed bool
	}{
		{caller: endpointCaller{name: "admin session", admin: true}, allowed: true},
		{caller: endpointCaller{name: "instance key", header: func(h *fasthttp.RequestHeader) { h.Set("X-API-Key", "instance-key") }}, allowed: true},
		{caller: endpointCaller{name: "scoped token", header: scopedTokenHeader(t)}, allowed: false},
		{caller: endpointCaller{name: "anonymous"}, allowed: false},
	}

	for _, tt := range callers {
		t.Run("POST "+tt.caller.name, func(t *testing.T) {
			env := &endpointTestEnv{buffer: NewPreviewBuffer(DefaultConfig())}
			req := endpointRequest(env, http.MethodPost, "/_system/renderlayout", tt.caller, `{}`)

			_, err := (&Endpoint{}).Handle(req)
			require.NoError(t, err)

			status := req.Req.Response.StatusCode()
			if tt.allowed {
				require.Equal(t, http.StatusBadRequest, status, "past auth, the empty input is refused")
			} else {
				require.Equal(t, http.StatusUnauthorized, status, string(req.Req.Response.Body()))
			}
		})

		t.Run("GET "+tt.caller.name, func(t *testing.T) {
			env := &endpointTestEnv{buffer: NewPreviewBuffer(DefaultConfig())}
			env.buffer.Push("<p>someone's preview</p>", nil)
			req := endpointRequest(env, http.MethodGet, "/_system/renderlayout", tt.caller, "")

			_, err := (&GetEndpoint{}).Handle(req)
			require.NoError(t, err)

			status := req.Req.Response.StatusCode()
			if tt.allowed {
				require.Equal(t, http.StatusOK, status)
			} else {
				require.Equal(t, http.StatusUnauthorized, status)
				require.NotContains(t, string(req.Req.Response.Body()), "someone's preview")
			}
		})
	}
}
