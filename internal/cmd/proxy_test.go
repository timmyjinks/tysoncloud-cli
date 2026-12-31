package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timmyjinks/tysoncloud-cli/internal/apitest"
)

// syncBuffer can be read while a command is still writing to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestProxy(t *testing.T) {
	object := func() apitest.Object {
		return apitest.Object{"name": "main", "engine": "postgres", "port": 5432,
			"env": map[string]string{"username": "app", "dbname": "app", "password": "db-secret"}}
	}
	t.Run("databases", func(t *testing.T) { testProxy(t, "databases", object(), "postgres://app@") })
	t.Run("services", func(t *testing.T) { testProxy(t, "services", object(), `service "main"`) })
	t.Run("github services", func(t *testing.T) { testProxy(t, "github_services", object(), `service "main"`) })
}

func testProxy(t *testing.T, kind string, object apitest.Object, message string) {
	h := newHarness(t)
	id, words := h.add(kind, object), strings.Split(strings.TrimSuffix(kind, "s"), "_")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	outReader, outWriter := io.Pipe()
	var stderr syncBuffer
	code := make(chan int, 1)
	go func() {
		a := &app{in: strings.NewReader(""), out: outWriter, err: &stderr}
		c := a.run(ctx, append(append([]string{"proxy"}, words...), "main", "--port", "0", "--json"))
		outWriter.Close()
		code <- c
	}()

	var ready struct {
		Host string
		Port int
	}
	if err := json.NewDecoder(outReader).Decode(&ready); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, outReader) }()
	if ready.Host != "127.0.0.1" || ready.Port == 0 {
		t.Fatalf("ready = %+v", ready)
	}
	addr := net.JoinHostPort(ready.Host, strconv.Itoa(ready.Port))
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		return conn
	}
	say := func(conn net.Conn, word string) {
		t.Helper()
		got := make([]byte, len(word))
		if _, err := io.WriteString(conn, word); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(conn, got); err != nil || string(got) != word {
			t.Fatalf("got %q, %v", got, err)
		}
	}

	first, second := dial(), dial()
	say(first, "one")
	say(second, "two")
	_, _ = io.WriteString(first, "quit")
	if _, err := first.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("after the database hung up: %v, want EOF", err)
	}
	say(second, "still here")

	h.ok(append(append([]string{"delete"}, words...), id, "--yes")...)
	if _, err := dial().Read(make([]byte, 1)); err == nil {
		t.Error("connected to something deleted")
	}
	say(second, "and still here")
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(stderr.String(), "Connection failed") && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case c := <-code:
		if c != 0 {
			t.Errorf("exit code %d", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("didn't stop")
	}
	msg := stderr.String()
	for _, want := range []string{addr, message, "Connection failed: We couldn't find that."} {
		if !strings.Contains(msg, want) {
			t.Errorf("stderr is missing %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "db-secret") {
		t.Errorf("password shown: %s", msg)
	}
}

func TestLocalPort(t *testing.T) {
	for port, want := range map[int]int{0: 0, 80: 8080, 443: 8443, 1023: 9023, 1024: 1024, 5432: 5432} {
		if got := localPort(port); got != want {
			t.Errorf("localPort(%d) = %d, want %d", port, got, want)
		}
	}
}

func TestProxyErrors(t *testing.T) {
	h := newHarness(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	taken := ln.Addr().(*net.TCPAddr).Port
	h.add("databases", apitest.Object{"name": "main", "engine": "postgres", "port": taken})

	h.fails("no database named", "proxy", "database", "nope")
	h.fails("already in use", "proxy", "database", "main")
	h.fails("already in use", "proxy", "database", "main", "--port", strconv.Itoa(taken))
	h.fails("--port must be", "proxy", "database", "main", "--port", "70000")
}
