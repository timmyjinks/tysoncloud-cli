package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"sync"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

const proxyHost = "127.0.0.1"

func (a *app) databasesProxy() *cobra.Command {
	var port int
	cmd := &cobra.Command{
		Use:   "proxy <database>",
		Short: "Reach a database from this computer",
		Long: `Open a port on this computer that leads to a database, until you press Ctrl-C.
Any Postgres client can use it. Only programs on this computer can connect, and
they still need the database's username and password, which
'databases get <database> --show-secrets' prints.

With --json, prints the host and port as JSON once it's ready.`,
		Example: "  tysoncloud databases proxy primary\n  tysoncloud databases proxy primary --port 5433",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			chosen := cmd.Flags().Changed("port")
			if chosen && (port < 0 || port > 65535) {
				return errors.New("--port must be between 0 and 65535")
			}
			ctx := cmd.Context()
			client, found, err := a.findDatabase(ctx, args[0])
			if err != nil {
				return err
			}
			database, err := client.Database(ctx, found.ID)
			if err != nil {
				return err
			}
			database.ProjectID = found.ProjectID
			if !chosen {
				port = database.Port
			}

			ln, err := net.Listen("tcp", net.JoinHostPort(proxyHost, strconv.Itoa(port)))
			if err != nil {
				if errors.Is(err, syscall.EADDRINUSE) {
					return fmt.Errorf("port %d is already in use on this computer; choose another with --port, or use --port 0 for any free one", port)
				}
				return err
			}
			defer ln.Close()
			if err := a.proxyReady(database, ln.Addr().(*net.TCPAddr).Port); err != nil {
				return err
			}
			return a.serveProxy(ctx, client, database, ln)
		},
	}
	cmd.Flags().IntVar(&port, "port", 0, "local port, or 0 for any free one (default the database's own port)")
	return cmd
}

func (a *app) proxyReady(d api.Database, port int) error {
	addr := net.JoinHostPort(proxyHost, strconv.Itoa(port))
	a.message("Forwarding %s to database %q. Press Ctrl-C to stop.", addr, d.Name)
	if user, name := d.Env["username"], d.Env["dbname"]; d.Engine == "postgres" && user != "" && name != "" {
		u := url.URL{Scheme: "postgres", User: url.User(user), Host: addr, Path: "/" + name}
		a.message("Connect to %s", u.String())
	}
	if a.json {
		return output.JSON(a.out, map[string]any{"host": proxyHost, "port": port})
	}
	return nil
}

// serveProxy gives every local connection its own tunnel. One failing doesn't
// stop the others, since database clients reconnect by themselves.
func (a *app) serveProxy(ctx context.Context, client *api.Client, d api.Database, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var tunnels sync.WaitGroup
	defer tunnels.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()

	var printing sync.Mutex
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		tunnels.Go(func() {
			if err := client.ProxyDatabase(ctx, d.ProjectID, d.ID, conn); err != nil && ctx.Err() == nil {
				printing.Lock()
				defer printing.Unlock()
				a.message("Connection failed: %v", err)
			}
		})
	}
}
