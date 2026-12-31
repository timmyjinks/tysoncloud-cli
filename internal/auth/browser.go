package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// LoginOptions configures both login flows.
type LoginOptions struct {
	ClerkURL string
	ClientID string
	Out      io.Writer          // instructions for the user
	Open     func(string) error // opens the browser; nil only prints the URL
	Timeout  time.Duration      // browser flow only; defaults to 5 minutes
}

const callbackPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>%[1]s</title></head>
<body style="font-family:system-ui;max-width:32rem;margin:20vh auto;text-align:center">
<h1>%[1]s</h1><p>%[2]s</p></body></html>
`

type callbackResult struct {
	code string
	err  error
}

// BrowserLogin runs the authorization code flow with PKCE, receiving the code
// on a loopback port.
func BrowserLogin(ctx context.Context, opts LoginOptions) (Credentials, error) {
	p, err := discover(ctx, opts.ClerkURL)
	if err != nil {
		return Credentials{}, err
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Credentials{}, fmt.Errorf("listen for the login callback: %w", err)
	}
	conf := p.oauth(opts.ClientID, fmt.Sprintf("http://%s/callback", listener.Addr()))
	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()

	results := make(chan callbackResult, 1)
	server := &http.Server{Handler: callbackHandler(p, state, results), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer func() {
		// Lets the "you can close this tab" page finish sending.
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			server.Close()
		}
	}()

	authURL := conf.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
	fmt.Fprintf(opts.Out, "Log in with your browser. If it doesn't open, visit:\n\n  %s\n\n", authURL)
	if opts.Open != nil {
		if err := opts.Open(authURL); err != nil {
			fmt.Fprintf(opts.Out, "Couldn't open a browser: %v\n", err)
		}
	}

	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var result callbackResult
	select {
	case result = <-results:
	case <-timer.C:
		return Credentials{}, fmt.Errorf("login timed out after %s; run `tysoncloud auth login` to try again", timeout)
	case <-ctx.Done():
		return Credentials{}, ctx.Err()
	}
	if result.err != nil {
		return Credentials{}, result.err
	}

	tok, err := conf.Exchange(withHTTPClient(ctx), result.code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Credentials{}, fmt.Errorf("couldn't finish logging in: %w", cleanError(err))
	}
	return credentials(tok, opts.ClerkURL, opts.ClientID), nil
}

// callbackHandler sends exactly one result. Requests without the right state
// are refused and ignored, so another page can't end or hijack the login.
func callbackHandler(p provider, state string, results chan<- callbackResult) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		page := func(status int, title, text string) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.WriteHeader(status)
			fmt.Fprintf(w, callbackPage, title, text)
		}

		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			page(http.StatusBadRequest, "Login not accepted", "This link doesn't match the login in progress. Go back to your terminal and try again.")
			return
		}

		var result callbackResult
		iss := q.Get("iss")
		switch {
		case (iss != "" || p.IssParamInAuth) && strings.TrimRight(iss, "/") != strings.TrimRight(p.Issuer, "/"):
			result.err = errors.New("the login answer came from an unexpected server")
		case q.Get("error") == "access_denied":
			result.err = errors.New("login was denied in the browser")
		case q.Get("error") != "":
			result.err = &oauthError{Code: q.Get("error"), Description: q.Get("error_description")}
		case q.Get("code") == "":
			result.err = errors.New("the login answer had no code")
		default:
			result.code = q.Get("code")
		}

		select {
		case results <- result:
		default:
			page(http.StatusBadRequest, "Login already handled", "You can close this tab.")
			return
		}
		if result.err != nil {
			page(http.StatusBadRequest, "Login failed", "Go back to your terminal for details.")
			return
		}
		page(http.StatusOK, "Login received", "You can close this tab and go back to your terminal.")
	})
	return mux
}
