package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/oauth2"
)

var errSessionEnded = errors.New("your login has expired; run `tysoncloud auth login`")

// StoredTokens supplies the logged-in user's access token, refreshing it when
// needed.
type StoredTokens struct {
	Store *Store
}

func (t StoredTokens) Token(ctx context.Context) (string, error) {
	c, err := t.Store.Load()
	if err != nil {
		return "", err
	}
	if !c.expired(time.Now()) {
		return c.AccessToken, nil
	}
	return t.refresh(ctx, func(c Credentials) bool { return c.expired(time.Now()) })
}

func (t StoredTokens) Refresh(ctx context.Context, rejected string) (string, error) {
	return t.refresh(ctx, func(c Credentials) bool { return c.AccessToken == rejected || c.expired(time.Now()) })
}

// refresh trades in the refresh token while holding the lock. Clerk replaces
// that token on every use, and reusing an old one can end the login, so the
// stored copy is read again under the lock and saved before letting go.
func (t StoredTokens) refresh(ctx context.Context, needed func(Credentials) bool) (string, error) {
	unlock, err := t.Store.Lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()

	c, err := t.Store.Load()
	if err != nil {
		return "", err
	}
	if !needed(c) {
		return c.AccessToken, nil
	}
	if c.RefreshToken == "" {
		return "", errSessionEnded
	}

	p, err := discover(ctx, c.ClerkURL)
	if err != nil {
		return "", fmt.Errorf("couldn't renew your login: %w", err)
	}

	// From here Ctrl-C must not interrupt: Clerk may already have replaced the
	// refresh token, and losing the new one would log the user out.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	tok, err := p.oauth(c.ClientID, "").TokenSource(withHTTPClient(ctx), &oauth2.Token{RefreshToken: c.RefreshToken}).Token()
	if err != nil {
		err = cleanError(err)
		if errorCode(err) == "invalid_grant" {
			return "", errSessionEnded
		}
		return "", fmt.Errorf("couldn't renew your login: %w", err)
	}

	renewed := credentials(tok, c.ClerkURL, c.ClientID)
	if err := t.Store.Save(renewed); err != nil {
		return "", fmt.Errorf("your login was renewed but couldn't be saved; run `tysoncloud auth login` again: %w", err)
	}
	return renewed.AccessToken, nil
}

// StaticToken is a token the user supplied, which the CLI can't refresh.
type StaticToken struct {
	Value    string
	Rejected error // returned when the API refuses the token
}

func (t StaticToken) Token(context.Context) (string, error) { return t.Value, nil }

func (t StaticToken) Refresh(context.Context, string) (string, error) { return "", t.Rejected }
