// Package api is a typed client for the TYSONCLOUD HTTP API.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxResponseSize = 10 << 20
	maxGetRetries   = 3
	maxRetryAfter   = time.Minute
)

// TokenSource supplies access tokens. Refresh is called with a token the API
// rejected and returns a different one, or an error that tells the user what to do.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	Refresh(ctx context.Context, rejected string) (string, error)
}

// ErrRejected means the API refused a freshly obtained token.
var ErrRejected = errors.New("the API rejected your login; run `tysoncloud auth login`")

type Client struct {
	baseURL string
	http    *http.Client
	tokens  TokenSource
	sleep   func(context.Context, time.Duration) error
}

func New(baseURL string, tokens TokenSource) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		tokens:  tokens,
		// Creates and edits deploy before they answer, so allow plenty of time.
		http: &http.Client{
			Timeout: 3 * time.Minute,
			// The API never redirects; following one could leak a request body.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		sleep: sleep,
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type response struct {
	status int
	header http.Header
	body   []byte
}

// do sends one API call. in and out may be nil; out is left alone when the
// response has no body, which is normal for most creates and updates.
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}

	token, err := c.tokens.Token(ctx)
	if err != nil {
		return err
	}

	refreshed := false
	for retries := 0; ; {
		res, err := c.send(ctx, method, path, body, token)
		if err != nil {
			return err
		}

		switch {
		case isAuthFailure(res.status, res.body):
			// Safe for writes too: the API checks the token before doing anything.
			if refreshed {
				return ErrRejected
			}
			if token, err = c.tokens.Refresh(ctx, token); err != nil {
				return err
			}
			refreshed = true

		case res.status == http.StatusTooManyRequests && method == http.MethodGet && retries < maxGetRetries:
			retries++
			if err := c.sleep(ctx, min(retryAfter(res.header, 5*time.Second), maxRetryAfter)); err != nil {
				return err
			}

		case res.status < 200 || res.status > 299:
			return newError(res.status, res.header, res.body)

		default:
			if out == nil || len(bytes.TrimSpace(res.body)) == 0 {
				return nil
			}
			if err := json.Unmarshal(res.body, out); err != nil {
				return fmt.Errorf("unexpected response from %s %s: %w", method, path, err)
			}
			return nil
		}
	}
}

func (c *Client) send(ctx context.Context, method, path string, body []byte, token string) (*response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, networkError(ctx, method, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize))
	if err != nil {
		return nil, networkError(ctx, method, err)
	}
	return &response{status: res.StatusCode, header: res.Header, body: data}, nil
}

func networkError(ctx context.Context, method string, err error) error {
	if method == http.MethodGet {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("couldn't reach TYSONCLOUD: %w", err)
	}
	return fmt.Errorf("lost contact with TYSONCLOUD; the change may still have gone through, so check before trying again: %w", err)
}

// isAuthFailure spots a bad token. Clerk's middleware answers those with an
// empty 401 or 403, while a 403 with a body is a real message such as a limit.
func isAuthFailure(status int, body []byte) bool {
	return status == http.StatusUnauthorized ||
		status == http.StatusForbidden && len(bytes.TrimSpace(body)) == 0
}

func retryAfter(h http.Header, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(h.Get("Retry-After"))
	if secs, err := strconv.Atoi(value); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(time.Until(at), 0)
	}
	return fallback
}

func path(segments ...string) string {
	var b strings.Builder
	for _, s := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(s))
	}
	return b.String()
}
