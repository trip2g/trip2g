package googleauth

import "errors"

// ErrEmailNotVerified means Google has not verified that the account owns the
// address, so the address names nobody.
var ErrEmailNotVerified = errors.New("google account email is not verified")

type UserInfo struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	VerifiedEmail bool   `json:"verified_email"`
}

// SignInEmail is the address a user is matched by: only one Google verified.
func (u UserInfo) SignInEmail() (string, error) {
	if !u.VerifiedEmail {
		return "", ErrEmailNotVerified
	}

	return u.Email, nil
}

type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}
