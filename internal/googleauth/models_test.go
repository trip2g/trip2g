package googleauth_test

import (
	"testing"

	"trip2g/internal/googleauth"

	"github.com/stretchr/testify/require"
)

func TestAnUnverifiedAddressIsNotASignInEmail(t *testing.T) {
	info := googleauth.UserInfo{Email: "admin@example.com", VerifiedEmail: false}

	_, err := info.SignInEmail()
	require.ErrorIs(t, err, googleauth.ErrEmailNotVerified)
}

func TestAVerifiedAddressIsTheSignInEmail(t *testing.T) {
	info := googleauth.UserInfo{Email: "admin@example.com", VerifiedEmail: true}

	email, err := info.SignInEmail()
	require.NoError(t, err)
	require.Equal(t, "admin@example.com", email)
}
