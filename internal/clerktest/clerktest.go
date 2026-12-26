// Package clerktest is a fake Clerk OAuth server for tests.
package clerktest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const ClientID = "test-client"

type Server struct {
	URL string

	mu         sync.Mutex
	issued     int
	refresh    string // the only refresh token currently valid
	refreshes  int
	revoked    []url.Values
	challenges map[string]string // code -> PKCE challenge
	redirects  map[string]string // code -> redirect_uri

	// Set these before use.
	NoDevice       bool
	FailRevoke     bool
	Scope          string            // scopes to list in access tokens; none by default
	UserinfoStatus int               // answer userinfo with this error instead
	Profile        map[string]string // what userinfo returns; defaults to Ada
	RefreshDelay   time.Duration
	DeviceInterval int      // seconds between polls; defaults to 5
	DeviceAnswers  []string // errors to answer polls with before succeeding
}

func New(t testing.TB) *Server {
	s := &Server{challenges: map[string]string{}, redirects: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.discovery)
	mux.HandleFunc("GET /.well-known/openid-configuration", s.openIDDiscovery)
	mux.HandleFunc("GET /oauth/authorize", s.authorize)
	mux.HandleFunc("POST /oauth/token", s.token)
	mux.HandleFunc("POST /custom/revoke", s.revoke)
	mux.HandleFunc("POST /oauth/device_authorization", s.device)
	mux.HandleFunc("GET /oauth/userinfo", s.userinfo)
	// Set the URL first: handlers read it, possibly for another process.
	srv := httptest.NewUnstartedServer(mux)
	s.URL = "http://" + srv.Listener.Addr().String()
	srv.Start()
	t.Cleanup(srv.Close)
	return s
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code string) {
	reply(w, 400, map[string]string{"error": code})
}

// JWT makes an unsigned token that looks like Clerk's.
func JWT(id string) string { return jwt(id, "") }

func jwt(id, scope string) string {
	if scope != "" {
		scope = `,"scope":"` + scope + `"`
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return enc(`{"alg":"none"}`) + "." + enc(`{"sub":"user_1","jti":"`+id+`"`+scope+`}`) + "." + enc("signature")
}

// discovery has no userinfo endpoint, like Clerk's.
func (s *Server) discovery(w http.ResponseWriter, _ *http.Request) {
	reply(w, 200, s.document())
}

func (s *Server) openIDDiscovery(w http.ResponseWriter, _ *http.Request) {
	doc := s.document()
	doc["userinfo_endpoint"] = s.URL + "/oauth/userinfo"
	reply(w, 200, doc)
}

func (s *Server) userinfo(w http.ResponseWriter, r *http.Request) {
	switch {
	case s.UserinfoStatus != 0:
		w.WriteHeader(s.UserinfoStatus)
	case !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "):
		w.WriteHeader(http.StatusUnauthorized)
	case s.Profile != nil:
		reply(w, 200, s.Profile)
	default:
		reply(w, 200, map[string]string{"sub": "user_1", "email": "a@example.com", "name": "Ada"})
	}
}

func (s *Server) document() map[string]any {
	doc := map[string]any{
		"issuer":                 s.URL,
		"authorization_endpoint": s.URL + "/oauth/authorize",
		"token_endpoint":         s.URL + "/oauth/token",
		"revocation_endpoint":    s.URL + "/custom/revoke",
	}
	if !s.NoDevice {
		doc["device_authorization_endpoint"] = s.URL + "/oauth/device_authorization"
	}
	return doc
}

// authorize approves at once and redirects back like a browser login would.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || redirect.Hostname() != "127.0.0.1" || redirect.Path != "/callback" ||
		q.Get("client_id") != ClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("scope") != "openid profile email offline_access" {
		http.Error(w, "bad authorize request", 400)
		return
	}
	s.mu.Lock()
	code := fmt.Sprintf("code-%d", len(s.challenges)+1)
	s.challenges[code] = q.Get("code_challenge")
	s.redirects[code] = q.Get("redirect_uri")
	s.mu.Unlock()
	redirect.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if r.PostForm.Get("client_id") != ClientID || r.PostForm.Has("client_secret") || r.Header.Get("Authorization") != "" {
		fail(w, "invalid_client")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		code := r.PostForm.Get("code")
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if c := s.challenges[code]; c == "" || c != base64.RawURLEncoding.EncodeToString(sum[:]) || s.redirects[code] != r.PostForm.Get("redirect_uri") {
			fail(w, "invalid_grant")
			return
		}
		delete(s.challenges, code)
	case "refresh_token":
		s.refreshes++
		time.Sleep(s.RefreshDelay)
		if r.PostForm.Get("refresh_token") != s.refresh {
			fail(w, "invalid_grant")
			return
		}
	case "urn:ietf:params:oauth:grant-type:device_code":
		if r.PostForm.Get("device_code") != "device-secret" {
			fail(w, "invalid_grant")
			return
		}
		if len(s.DeviceAnswers) > 0 {
			answer := s.DeviceAnswers[0]
			s.DeviceAnswers = s.DeviceAnswers[1:]
			if answer == "hangup" {
				panic(http.ErrAbortHandler)
			}
			fail(w, answer)
			return
		}
	default:
		fail(w, "unsupported_grant_type")
		return
	}
	reply(w, 200, s.issue())
}

func (s *Server) issue() map[string]any {
	s.issued++
	s.refresh = fmt.Sprintf("refresh-secret-%d", s.issued)
	return map[string]any{
		"access_token":  jwt(fmt.Sprint("access-", s.issued), s.Scope),
		"refresh_token": s.refresh,
		"token_type":    "bearer",
		"expires_in":    3600,
	}
}

// Issue returns a fresh token pair, as if a login had happened.
func (s *Server) Issue() (access, refresh string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok := s.issue()
	return tok["access_token"].(string), s.refresh
}

func (s *Server) Refreshes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshes
}

// Revoked returns the revocation requests received.
func (s *Server) Revoked() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revoked
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = append(s.revoked, r.PostForm)
	if s.FailRevoke {
		w.WriteHeader(500)
	}
}

func (s *Server) device(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if r.PostForm.Get("client_id") != ClientID || r.PostForm.Get("scope") == "" || r.PostForm.Has("code_challenge") {
		fail(w, "invalid_client")
		return
	}
	interval := s.DeviceInterval
	if interval == 0 {
		interval = 5
	}
	reply(w, 200, map[string]any{
		"device_code": "device-secret", "user_code": "ABCD-EFGH",
		"verification_uri":          s.URL + "/device",
		"verification_uri_complete": s.URL + "/device?user_code=ABCD-EFGH",
		"expires_in":                600, "interval": interval,
	})
}
