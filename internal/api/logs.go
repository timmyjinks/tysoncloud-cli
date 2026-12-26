package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const pingInterval = 30 * time.Second

// streamLogs calls line for each log line until the server ends the stream or
// ctx is cancelled, both of which return nil.
func (c *Client) streamLogs(ctx context.Context, path string, line func(string) error) error {
	conn, err := c.dialSocket(ctx, path, "log stream")
	if err != nil {
		return err
	}
	defer conn.Close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				conn.Close() // unblocks ReadMessage
				return
			case <-ticker.C:
				// Keeps proxies from dropping a quiet stream. The server doesn't
				// read, so no pong ever comes back and none is expected.
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
			}
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			// The server hangs up without a close frame when a stream ends.
			var closed *websocket.CloseError
			if errors.As(err, &closed) || errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("log stream failed: %w", err)
		}

		var msg struct {
			Message *string `json:"message"`
		}
		text := string(data)
		if json.Unmarshal(data, &msg) == nil && msg.Message != nil {
			text = *msg.Message
		}
		if err := line(strings.TrimRight(text, "\r\n")); err != nil {
			return err
		}
	}
}

// dialSocket opens a WebSocket, refreshing the login if needed. what names it in
// errors.
func (c *Client) dialSocket(ctx context.Context, path, what string) (*websocket.Conn, error) {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, err
	}

	wsURL := "ws" + strings.TrimPrefix(c.baseURL, "http") + path
	for refreshed := false; ; refreshed = true {
		dialer := websocket.Dialer{
			Proxy:            http.ProxyFromEnvironment,
			HandshakeTimeout: 30 * time.Second,
			ReadBufferSize:   tunnelBufferSize,
			WriteBufferSize:  tunnelBufferSize,
			// The token travels as a subprotocol, which is how the API expects it.
			Subprotocols: []string{"bearer", token},
		}
		conn, res, err := dialer.DialContext(ctx, wsURL, nil)
		if err == nil {
			return conn, nil
		}
		if res == nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("couldn't open the %s: %w", what, err)
		}

		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		res.Body.Close()
		if !isAuthFailure(res.StatusCode, body) {
			return nil, newError(res.StatusCode, res.Header, body)
		}
		if refreshed {
			return nil, ErrRejected
		}
		if token, err = c.tokens.Refresh(ctx, token); err != nil {
			return nil, err
		}
	}
}
