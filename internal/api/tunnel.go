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
	defer conn.Close()
	ws, err := c.dialSocket(ctx, path("projects", project, "databases", id, "proxy"), "database connection")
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
		return fmt.Errorf("lost the database connection: %w", err)
	}
	return nil
}

// tunnel copies bytes both ways until either side ends. Both ends ping: a peer
// that is stuck writing can't read, so it can't answer pings, but it can still
// send its own.
func tunnel(ws *websocket.Conn, conn net.Conn) error {
	alive := func() error { return ws.SetReadDeadline(time.Now().Add(tunnelPeerTimeout)) }
	ws.SetPongHandler(func(string) error { return alive() })
	ws.SetPingHandler(func(data string) error {
		_ = ws.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(tunnelWriteTimeout))
		return alive()
	})

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				_ = ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(tunnelWriteTimeout))
			}
		}
	}()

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
