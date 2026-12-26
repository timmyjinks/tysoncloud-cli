package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func shellServer(t *testing.T, serve func(*websocket.Conn)) *Client {
	t.Helper()
	up := websocket.Upgrader{Subprotocols: []string{"bearer"}}
	c, _, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if p := websocket.Subprotocols(r); len(p) != 2 || p[1] != "new" {
			w.WriteHeader(401)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		serve(ws)
	})
	return c
}

func TestShell(t *testing.T) {
	c := shellServer(t, func(ws *websocket.Conn) {
		var start struct {
			Command    []string
			TTY        bool
			Term       string
			Cols, Rows int
		}
		if err := ws.ReadJSON(&start); err != nil || strings.Join(start.Command, "|") != "sort|-r" || !start.TTY || start.Term != "xterm" || start.Cols != 80 || start.Rows != 24 {
			t.Errorf("start = %+v, %v", start, err)
		}
		var stdin, texts string
		for !strings.Contains(texts, "eof") || !strings.Contains(texts, "120") {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				t.Error(err)
				return
			}
			if kind == websocket.BinaryMessage {
				stdin += string(data)
			} else {
				texts += string(data)
			}
		}
		if stdin != "input" || !strings.Contains(texts, `{"cols":120,"rows":40}`) {
			t.Errorf("stdin %q, texts %q", stdin, texts)
		}
		ws.WriteMessage(websocket.BinaryMessage, []byte("\x01out"))
		ws.WriteMessage(websocket.BinaryMessage, []byte("\x02err"))
		ws.WriteMessage(websocket.TextMessage, []byte(`{"exit":3}`))
	})
	resize := make(chan TerminalSize, 1)
	resize <- TerminalSize{Cols: 120, Rows: 40}
	var stdout, stderr bytes.Buffer
	code, err := c.ServiceShell(context.Background(), "p", "s", ShellOptions{
		Command: []string{"sort", "-r"}, TTY: true, Term: "xterm", Size: TerminalSize{Cols: 80, Rows: 24}, Resize: resize,
		Stdin: strings.NewReader("input"), Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil || code != 3 || stdout.String() != "out" || stderr.String() != "err" {
		t.Errorf("code %d, err %v, stdout %q, stderr %q", code, err, &stdout, &stderr)
	}
}

func TestShellFailures(t *testing.T) {
	opts := ShellOptions{Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	c := shellServer(t, func(ws *websocket.Conn) { ws.WriteJSON(map[string]string{"error": "No shell."}) })
	if _, err := c.ServiceShell(context.Background(), "p", "s", opts); err == nil || err.Error() != "No shell." {
		t.Errorf("err = %v", err)
	}
	c = shellServer(t, func(*websocket.Conn) {})
	if _, err := c.ServiceShell(context.Background(), "p", "s", opts); err == nil || !strings.Contains(err.Error(), "lost the connection") {
		t.Errorf("dropped: err = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c = shellServer(t, func(ws *websocket.Conn) {
		_, _, _ = ws.ReadMessage()
		cancel()
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	})
	if _, err := c.ServiceShell(ctx, "p", "s", opts); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: err = %v", err)
	}
}
