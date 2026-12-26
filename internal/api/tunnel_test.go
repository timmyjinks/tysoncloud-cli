package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// startProxy runs ProxyDatabase against serve and returns the local program's
// end of the connection.
func startProxy(t *testing.T, ctx context.Context, serve func(*websocket.Conn)) (net.Conn, <-chan error) {
	t.Helper()
	up := websocket.Upgrader{Subprotocols: []string{"bearer"}}
	c, _, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if p := websocket.Subprotocols(r); len(p) != 2 || p[1] != "new" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/projects/p/databases/d/proxy" {
			t.Errorf("path = %s", r.URL.Path)
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		serve(ws)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	local, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.ProxyDatabase(ctx, "p", "d", conn) }()
	return local, done
}

func echo(ws *websocket.Conn) {
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil || ws.WriteMessage(kind, data) != nil {
			return
		}
	}
}

func finished(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("the proxy didn't stop")
		return nil
	}
}

func TestProxyCopiesBothWays(t *testing.T) {
	local, done := startProxy(t, context.Background(), echo)
	payload := make([]byte, 3<<20)
	_, _ = rand.Read(payload)
	go func() { _, _ = local.Write(payload) }()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(local, got); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("err %v, equal %v", err, bytes.Equal(got, payload))
	}
	local.Close()
	if err := finished(t, done); err != nil {
		t.Errorf("after the program hung up: %v", err)
	}
}

func TestProxyDatabaseCloses(t *testing.T) {
	local, done := startProxy(t, context.Background(), func(ws *websocket.Conn) {
		_ = ws.WriteMessage(websocket.BinaryMessage, []byte("bye"))
		_ = ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		_, _, _ = ws.ReadMessage()
	})
	if got, err := io.ReadAll(local); err != nil || string(got) != "bye" {
		t.Errorf("read %q, %v", got, err)
	}
	if err := finished(t, done); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestProxyReportsLostConnection(t *testing.T) {
	local, done := startProxy(t, context.Background(), func(*websocket.Conn) {})
	if _, err := io.ReadAll(local); err != nil {
		t.Errorf("read: %v", err)
	}
	if err := finished(t, done); err == nil {
		t.Error("a dropped connection wasn't reported")
	}
}

func TestProxyStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	local, done := startProxy(t, ctx, echo)
	_, _ = local.Write([]byte("x"))
	_, _ = io.ReadFull(local, make([]byte, 1))
	cancel()
	if err := finished(t, done); err != nil {
		t.Errorf("err = %v", err)
	}
}
