package usertoken_test

import (
	"context"
	"testing"
	"time"

	"trip2g/internal/hotauthtoken"
	"trip2g/internal/model"
	"trip2g/internal/purchasetoken"
	"trip2g/internal/tgauthtoken"
	"trip2g/internal/usertoken"

	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

const purposeSecret = "shared-secret"

func purposeManager() *usertoken.Manager {
	return usertoken.NewManager(usertoken.Config{CookieName: "trip2g_token", Secret: purposeSecret, ExpiresIn: time.Hour, Insecure: true})
}

func otherPurposeTokens(t *testing.T) map[string]string {
	t.Helper()

	purchase, err := purchasetoken.NewManager(purchasetoken.Config{Secret: purposeSecret, ExpiresIn: time.Hour}).
		NewToken(model.PurchaseToken{PurchaseID: "p1"})
	require.NoError(t, err)

	hat, err := hotauthtoken.NewManager(hotauthtoken.Config{Secret: purposeSecret, ExpiresIn: time.Hour}).
		NewToken(model.HotAuthToken{Email: "reader@example.com"})
	require.NoError(t, err)

	tg, err := tgauthtoken.NewManager(tgauthtoken.Config{Secret: purposeSecret, ExpiresIn: time.Hour}).
		NewToken(model.TgAuthToken{ChatID: 1, BotID: 2})
	require.NoError(t, err)

	return map[string]string{"purchase": purchase, "hot auth": hat, "tg auth": tg}
}

func cookieRequest(value string) *fasthttp.RequestCtx {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetCookie("trip2g_token", value)
	return ctx
}

func TestOtherTokenKindsAreNotASessionAsBearer(t *testing.T) {
	mgr := purposeManager()

	for name, token := range otherPurposeTokens(t) {
		data, err := mgr.ParseToken(context.Background(), token)
		require.NoError(t, err, name)
		require.Nil(t, data, "a %s token must not open a session", name)
	}
}

func TestOtherTokenKindsAreNotASessionAsCookie(t *testing.T) {
	mgr := purposeManager()

	for name, token := range otherPurposeTokens(t) {
		data, err := mgr.Extract(cookieRequest(token))
		require.NoError(t, err, name)
		require.Nil(t, data, "a %s token must not open a session", name)
	}
}

func signRaw(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(purposeSecret))
	require.NoError(t, err)
	return signed
}

func TestASessionNeedsAPositiveUserID(t *testing.T) {
	mgr := purposeManager()
	exp := time.Now().Add(time.Hour).Unix()

	for name, claims := range map[string]jwt.MapClaims{
		"no user id":           {"r": "user", "typ": "session", "exp": exp},
		"user id zero":         {"i": 0, "r": "admin", "typ": "session", "exp": exp},
		"negative id":          {"i": -1, "r": "user", "typ": "session", "exp": exp},
		"legacy, user id zero": {"i": 0, "r": "user", "exp": exp},
	} {
		data, err := mgr.ParseToken(context.Background(), signRaw(t, claims))
		require.NoError(t, err, name)
		require.Nil(t, data, name)
	}
}

func TestARealSessionStillWorks(t *testing.T) {
	mgr := purposeManager()

	stored, err := mgr.Store(&fasthttp.RequestCtx{}, usertoken.Data{ID: 7, Role: "user"})
	require.NoError(t, err)

	asBearer, err := mgr.ParseToken(context.Background(), stored.JWT)
	require.NoError(t, err)
	require.Equal(t, 7, asBearer.ID)

	asCookie, err := mgr.Extract(cookieRequest(stored.JWT))
	require.NoError(t, err)
	require.Equal(t, 7, asCookie.ID)
}

func TestASessionIssuedBeforeTheMarkerStillWorks(t *testing.T) {
	mgr := purposeManager()
	now := time.Now()

	legacy := signRaw(t, jwt.MapClaims{"i": 9, "r": "user", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})

	data, err := mgr.ParseToken(context.Background(), legacy)
	require.NoError(t, err)
	require.Equal(t, 9, data.ID)
}

func TestASessionCarriesTheSessionMarker(t *testing.T) {
	stored, err := purposeManager().Store(&fasthttp.RequestCtx{}, usertoken.Data{ID: 7, Role: "user"})
	require.NoError(t, err)

	claims := jwt.MapClaims{}
	_, _, err = jwt.NewParser().ParseUnverified(stored.JWT, claims)
	require.NoError(t, err)
	require.Equal(t, "session", claims["typ"])
}

func TestAnUnknownTokenTypeIsNotASession(t *testing.T) {
	token := signRaw(t, jwt.MapClaims{"i": 9, "r": "user", "typ": "other", "exp": time.Now().Add(time.Hour).Unix()})

	data, err := purposeManager().ParseToken(context.Background(), token)
	require.NoError(t, err)
	require.Nil(t, data)
}
