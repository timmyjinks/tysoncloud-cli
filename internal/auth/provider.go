package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

// Clerk publishes two discovery documents. Only the OpenID one lists the
// userinfo endpoint.
const (
	oauthDocument  = "oauth-authorization-server"
	openIDDocument = "openid-configuration"
)

// ErrProfileRefused means Clerk won't share the profile with this login: it
// lacks the scopes for it, or was ended at Clerk. A new login fixes both.
var ErrProfileRefused = errors.New("this login isn't allowed to read your profile")

var scopes = []string{"openid", "profile", "email", "offline_access"}

// httpClient never follows redirects: a 307 would resend tokens elsewhere.
var httpClient = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// provider is the part of Clerk's discovery documents the CLI uses.
type provider struct {
	Issuer         string `json:"issuer"`
	AuthURL        string `json:"authorization_endpoint"`
	TokenURL       string `json:"token_endpoint"`
	DeviceAuthURL  string `json:"device_authorization_endpoint"`
	RevocationURL  string `json:"revocation_endpoint"`
	UserinfoURL    string `json:"userinfo_endpoint"`
	IssParamInAuth bool   `json:"authorization_response_iss_parameter_supported"`
}

func discover(ctx context.Context, clerkURL string) (provider, error) {
	return readDiscovery(ctx, clerkURL, oauthDocument)
}

func readDiscovery(ctx context.Context, clerkURL, document string) (provider, error) {
	var p provider
	discoveryURL := clerkURL + "/.well-known/" + document
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return p, err
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return p, fmt.Errorf("couldn't reach Clerk: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return p, fmt.Errorf("couldn't read Clerk's login settings: %s answered HTTP %d", discoveryURL, res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&p); err != nil {
		return p, fmt.Errorf("couldn't read Clerk's login settings from %s: %w", discoveryURL, err)
	}

	if strings.TrimRight(p.Issuer, "/") != clerkURL {
		return p, fmt.Errorf("Clerk URL mismatch: %s identifies itself as %q", clerkURL, p.Issuer)
	}
	for name, endpoint := range map[string]string{"authorization": p.AuthURL, "token": p.TokenURL} {
		if endpoint == "" {
			return p, fmt.Errorf("Clerk's login settings have no %s endpoint", name)
		}
	}
	for _, endpoint := range []string{p.AuthURL, p.TokenURL, p.DeviceAuthURL, p.RevocationURL, p.UserinfoURL} {
		if endpoint == "" {
			continue
		}
		if _, err := config.CheckURL(endpoint); err != nil {
			return p, fmt.Errorf("Clerk's login settings: %w", err)
		}
	}
	return p, nil
}

func (p provider) oauth(clientID, redirectURL string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:    clientID,
		RedirectURL: redirectURL,
		Scopes:      scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:       p.AuthURL,
			TokenURL:      p.TokenURL,
			DeviceAuthURL: p.DeviceAuthURL,
			// Public clients have no secret; client_id goes in the form.
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
}

func withHTTPClient(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, httpClient)
}

func credentials(tok *oauth2.Token, clerkURL, clientID string) Credentials {
	c := Credentials{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		Expiry:       tok.Expiry,
		ClerkURL:     clerkURL,
		ClientID:     clientID,
	}
	if c.Expiry.IsZero() {
		if claims, ok := ParseClaims(c.AccessToken); ok && claims.Expiry > 0 {
			c.Expiry = time.Unix(claims.Expiry, 0)
		}
	}
	return c
}

// oauthError is an OAuth failure reduced to what is safe to print. The library's
// own error can include the raw response body.
type oauthError struct {
	Status      int
	Code        string
	Description string
}

func (e *oauthError) Error() string {
	switch {
	case e.Code != "" && e.Description != "":
		return fmt.Sprintf("Clerk refused the request: %s (%s)", e.Description, e.Code)
	case e.Code != "":
		return "Clerk refused the request: " + e.Code
	}
	return fmt.Sprintf("Clerk answered with HTTP %d", e.Status)
}

func (e *oauthError) temporary() bool {
	return e.Status >= 500 || e.Status == http.StatusTooManyRequests
}

func cleanError(err error) error {
	var retrieve *oauth2.RetrieveError
	if !errors.As(err, &retrieve) {
		return err
	}
	e := &oauthError{Code: retrieve.ErrorCode, Description: retrieve.ErrorDescription}
	if retrieve.Response != nil {
		e.Status = retrieve.Response.StatusCode
	}
	return e
}

func errorCode(err error) string {
	var e *oauthError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Revoke ends a login at Clerk by revoking its refresh token.
func Revoke(ctx context.Context, c Credentials) error {
	if c.RefreshToken == "" {
		return nil
	}
	endpoint := c.ClerkURL + "/oauth/token/revoke"
	if p, err := discover(ctx, c.ClerkURL); err == nil && p.RevocationURL != "" {
		endpoint = p.RevocationURL
	}

	form := url.Values{
		"token":           {c.RefreshToken},
		"token_type_hint": {"refresh_token"},
		"client_id":       {c.ClientID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("Clerk answered with HTTP %d", res.StatusCode)
	}
	return nil
}

// User identifies the account behind a login.
type User struct {
	ID    string `json:"sub"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// Userinfo asks Clerk who an access token belongs to.
func Userinfo(ctx context.Context, clerkURL, accessToken string) (User, error) {
	var u User
	p, err := readDiscovery(ctx, clerkURL, openIDDocument)
	if err != nil {
		return u, err
	}
	if p.UserinfoURL == "" {
		return u, errors.New("Clerk has no userinfo endpoint")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.UserinfoURL, nil)
	if err != nil {
		return u, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	res, err := httpClient.Do(req)
	if err != nil {
		return u, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return u, ErrProfileRefused
	}
	if res.StatusCode != http.StatusOK {
		return u, fmt.Errorf("Clerk's userinfo endpoint answered with HTTP %d", res.StatusCode)
	}
	return u, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&u)
}

// Claims are read from a token without checking its signature, so they are only
// good for display and for guessing the expiry. The API does the real check.
type Claims struct {
	Subject string `json:"sub"`
	Email   string `json:"email"`
	Expiry  int64  `json:"exp"`
	Scope   string `json:"scope"`
}

// LacksProfile reports whether the token says it was issued without a scope the
// profile needs. A token that doesn't list its scopes gets the benefit of the
// doubt.
func (c Claims) LacksProfile() bool {
	granted := strings.Fields(c.Scope)
	if len(granted) == 0 {
		return false
	}
	for _, scope := range []string{"openid", "profile", "email"} {
		if !slices.Contains(granted, scope) {
			return true
		}
	}
	return false
}

// ParseClaims reports false when the token isn't a JWT.
func ParseClaims(token string) (Claims, bool) {
	var c Claims
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	return c, err == nil && json.Unmarshal(payload, &c) == nil
}
