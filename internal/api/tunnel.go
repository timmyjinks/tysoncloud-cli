package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	tunnelBufferSize   = 32 << 10
	tunnelPeerTimeout  = 90 * time.Second
	tunnelWriteTimeout = 10 * time.Second
	tunnelCloseTimeout = 5 * time.Second
)

// ProxyDatabase tunnels conn to a database until either side closes or ctx is
// cancelled, all of which return nil. It always closes conn.
func (c *Client) ProxyDatabase(ctx context.Context, project, id string, conn net.Conn) error {
	return c.proxy(ctx, path("projects", project, "databases", id, "proxy"), conn)
}

// ProxyService is ProxyDatabase for a service's port.
func (c *Client) ProxyService(ctx context.Context, project, id string, conn net.Conn) error {
	return c.proxy(ctx, path("projects", project, "docker_services", id, "proxy"), conn)
}

// ProxyGithubService is ProxyDatabase for a GitHub service's port.
func (c *Client) ProxyGithubService(ctx context.Context, project, id string, conn net.Conn) error {
	return c.proxy(ctx, path("projects", project, "github_services", id, "proxy"), conn)
}

func (c *Client) proxy(ctx context.Context, path string, conn net.Conn) error {
	defer conn.Close()
	ws, err := c.dialSocket(ctx, path, "connection")
	if err != nil {
		return err
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() {
		ws.Close()
		conn.Close()
	})
	defer stop()

	if err := tunnel(ws, conn); err != nil && ctx.Err() == nil {
		return fmt.Errorf("the connection was lost: %w", err)
	}
	return nil
}

// keepAlive pings the server until done is closed. The function it returns must
// be called before every read; it gives the server more time. Both ends ping: a
// peer that is stuck writing can't read, so it can't answer pings, but it can
// still send its own.
func keepAlive(ws *websocket.Conn, done <-chan struct{}) (alive func() error) {
	alive = func() error { return ws.SetReadDeadline(time.Now().Add(tunnelPeerTimeout)) }
	ws.SetPongHandler(func(string) error { return alive() })
	ws.SetPingHandler(func(data string) error {
		_ = ws.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(tunnelWriteTimeout))
		return alive()
	})
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				_ = ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(tunnelWriteTimeout))
			}
		}
	}()
	return alive
}

// tunnel copies bytes both ways until either side ends.
func tunnel(ws *websocket.Conn, conn net.Conn) error {
	stop := make(chan struct{})
	defer close(stop)
	alive := keepAlive(ws, stop)

	var localClosed atomic.Bool
	done := make(chan error, 1)
	go func() {
		var failure error
		defer func() {
			conn.Close()
			done <- failure
		}()
		for {
			_ = alive()
			_, data, err := ws.ReadMessage()
			if err != nil {
				if !localClosed.Load() && !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
					failure = err
				}
				ws.Close()
				return
			}
			if _, err := conn.Write(data); err != nil {
				return // the local program hung up
			}
		}
	}()

	buf := make([]byte, tunnelBufferSize)
	for {
		n, err := conn.Read(buf)
		if n > 0 && ws.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
			break
		}
		if err != nil {
			localClosed.Store(true)
			break
		}
	}

	_ = ws.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(tunnelWriteTimeout))
	timer := time.AfterFunc(tunnelCloseTimeout, func() {
		ws.Close()
		conn.Close()
	})
	defer timer.Stop()
	err := <-done
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
