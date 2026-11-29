package usertoken_test

import (
	"context"
	"testing"
	"time"

	"trip2g/internal/shortapitoken"
	"trip2g/internal/usertoken"

	"github.com/stretchr/testify/require"
)

func TestAShortAPITokenIsNotASession(t *testing.T) {
	const secret = "shared-secret"
	mgr := usertoken.NewManager(usertoken.Config{CookieName: "trip2g_token", Secret: secret, ExpiresIn: time.Hour, Insecure: true})

	token, err := shortapitoken.Sign(shortapitoken.Data{ReadPatterns: []string{"boards/**"}}, secret, time.Hour)
	require.NoError(t, err)

	data, err := mgr.ParseToken(context.Background(), token)
	require.NoError(t, err)
	require.Nil(t, data, "a short API token signed with the session secret must not open a session")
}
