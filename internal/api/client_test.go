package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type fakeTokens struct{ refreshes int }

func (f *fakeTokens) Token(context.Context) (string, error) { return "old", nil }
func (f *fakeTokens) Refresh(_ context.Context, rejected string) (string, error) {
	f.refreshes++
	return "new", nil
}

func setup(t *testing.T, h http.HandlerFunc) (*Client, *fakeTokens, *[]time.Duration) {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	tokens := &fakeTokens{}
	c := New(srv.URL, tokens)
	var sleeps []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }
	return c, tokens, &sleeps
}

func TestAuthFailures(t *testing.T) {
	for _, status := range []int{401, 403} {
		var auths []string
		c, tokens, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
			auths = append(auths, r.Header.Get("Authorization"))
			if r.Header.Get("Authorization") != "Bearer new" {
				w.WriteHeader(status)
				return
			}
			io.WriteString(w, `[{"id":"1","name":"a"}]`)
		})
		projects, err := c.Projects(context.Background())
		if err != nil || len(projects) != 1 || tokens.refreshes != 1 {
			t.Errorf("%d: %v, %v, %d refreshes (%v)", status, projects, err, tokens.refreshes, auths)
		}
	}

	c, tokens, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
	if _, err := c.Projects(context.Background()); !errors.Is(err, ErrRejected) || tokens.refreshes != 1 {
		t.Errorf("still empty 403: %v, %d refreshes", err, tokens.refreshes)
	}
}

func TestForbiddenWithMessage(t *testing.T) {
	c, tokens, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"error":"You've reached the limit of 10 projects."}`)
	})
	err := c.CreateProject(context.Background(), "x")
	if err == nil || err.Error() != "You've reached the limit of 10 projects." || tokens.refreshes != 0 {
		t.Errorf("err = %v, %d refreshes", err, tokens.refreshes)
	}
}

func TestRateLimit(t *testing.T) {
	calls := 0
	c, _, sleeps := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 2 {
			io.WriteString(w, `[]`)
			return
		}
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(429)
		io.WriteString(w, `{"error":"Too fast."}`)
	})
	if _, err := c.Projects(context.Background()); err != nil || len(*sleeps) != 1 || (*sleeps)[0] != 7*time.Second {
		t.Errorf("GET: %v, sleeps %v", err, *sleeps)
	}

	calls, *sleeps = 2, nil
	err := c.CreateProject(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "7s") || calls != 3 || len(*sleeps) != 0 {
		t.Errorf("POST: %v after %d calls, sleeps %v", err, calls-2, *sleeps)
	}
}

func TestErrorBodies(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":"The config has some problems.","issues":[{"line":3,"message":"bad"}]}`: "The config has some problems.",
		"<html><head><title>502 Bad\n Gateway</title></head></html>":                      "502 Bad Gateway",
		"": "HTTP 502",
	} {
		c, _, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(502)
			io.WriteString(w, body)
		})
		err := c.CreateProject(context.Background(), "p")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v", body, err)
		}
		var apiErr *Error
		if strings.Contains(body, "issues") && (!errors.As(err, &apiErr) || len(apiErr.Issues) != 1 || apiErr.Issues[0].Line != 3) {
			t.Errorf("issues lost: %+v", apiErr)
		}
	}
}

func TestLogs(t *testing.T) {
	up := websocket.Upgrader{Subprotocols: []string{"bearer"}}
	c, tokens, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if p := websocket.Subprotocols(r); len(p) != 2 || p[0] != "bearer" || p[1] != "new" {
			w.WriteHeader(401)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close() // no close frame, like the real API
		ws.WriteJSON(map[string]string{"message": "one\n"})
		ws.WriteJSON(map[string]string{"message": ""})
		ws.WriteJSON(map[string]string{"message": "two"})
	})
	var lines []string
	err := c.ServiceLogs(context.Background(), "p", "s", false, func(l string) error { lines = append(lines, l); return nil })
	if err != nil || strings.Join(lines, "|") != "one||two" || tokens.refreshes != 1 {
		t.Errorf("lines %q, err %v, %d refreshes", lines, err, tokens.refreshes)
	}
}

func TestLogsStopOnCancel(t *testing.T) {
	up := websocket.Upgrader{Subprotocols: []string{"bearer"}}
	c, _, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		ws.WriteJSON(map[string]string{"message": "one"})
		ws.ReadMessage() // until the client leaves
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := c.ServiceLogs(ctx, "p", "s", false, func(string) error { cancel(); return nil }); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestLogsNotFound(t *testing.T) {
	c, _, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		io.WriteString(w, `{"error":"We couldn't find that service."}`)
	})
	if err := c.ServiceLogs(context.Background(), "p", "s", false, nil); !IsNotFound(err) || err.Error() != "We couldn't find that service." {
		t.Errorf("err = %v", err)
	}
}

func TestDatabaseLogsOnAnOlderAPI(t *testing.T) {
	c, _, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusMethodNotAllowed) })
	err := c.DatabaseLogs(context.Background(), "p", "d", func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "doesn't support database logs") {
		t.Errorf("err = %v", err)
	}
}
