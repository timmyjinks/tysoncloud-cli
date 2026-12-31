package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type TerminalSize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

type ShellOptions struct {
	Command []string // empty for an interactive shell
	TTY     bool
	Term    string // the TERM to use for an interactive shell
	Size    TerminalSize
	Resize  <-chan TerminalSize
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

const shellStderr = 2 // first byte of a message holding stderr; stdout is 1

// ServiceShell runs a command in a service's container and returns its exit code.
func (c *Client) ServiceShell(ctx context.Context, project, id string, opts ShellOptions) (int, error) {
	return c.shell(ctx, path("projects", project, "docker_services", id, "shell"), opts)
}

func (c *Client) GithubServiceShell(ctx context.Context, project, id string, opts ShellOptions) (int, error) {
	return c.shell(ctx, path("projects", project, "github_services", id, "shell"), opts)
}

func (c *Client) shell(ctx context.Context, path string, opts ShellOptions) (int, error) {
	ws, err := c.dialSocket(ctx, path, "shell")
	if err != nil {
		return 0, err
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()

	var writing sync.Mutex
	send := func(kind int, data []byte) error {
		writing.Lock()
		defer writing.Unlock()
		return ws.WriteMessage(kind, data)
	}
	sendJSON := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return send(websocket.TextMessage, data)
	}

	if err := sendJSON(map[string]any{
		"command": opts.Command, "tty": opts.TTY, "term": opts.Term, "cols": opts.Size.Cols, "rows": opts.Size.Rows,
	}); err != nil {
		return 0, fmt.Errorf("couldn't open the shell: %w", err)
	}

	done := make(chan struct{})
	defer close(done)
	alive := keepAlive(ws, done)
	go func() {
		buf := make([]byte, tunnelBufferSize)
		for {
			n, err := opts.Stdin.Read(buf)
			if n > 0 && send(websocket.BinaryMessage, buf[:n]) != nil {
				return
			}
			if err != nil {
				_ = sendJSON(map[string]bool{"eof": true})
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case <-done:
				return
			case size, ok := <-opts.Resize:
				if !ok || sendJSON(size) != nil {
					return
				}
			}
		}
	}()

	for {
		_ = alive()
		kind, data, err := ws.ReadMessage()
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if err != nil {
			return 0, fmt.Errorf("lost the connection to the shell: %w", err)
		}
		if kind == websocket.TextMessage {
			var end struct {
				Exit  *int   `json:"exit"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(data, &end); err != nil {
				return 0, fmt.Errorf("unexpected message from the shell: %w", err)
			}
			_ = ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
			if end.Exit == nil {
				return 0, errors.New(end.Error)
			}
			return *end.Exit, nil
		}
		if len(data) == 0 {
			continue
		}
		out := opts.Stdout
		if data[0] == shellStderr {
			out = opts.Stderr
		}
		if _, err := out.Write(data[1:]); err != nil {
			return 0, err
		}
	}
}
