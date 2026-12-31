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

// proxyTarget is what a local port leads to.
type proxyTarget struct {
	name string // as shown to the user, such as `database "main"`
	port int
	// connect tunnels one local connection and closes it.
	connect func(ctx context.Context, conn net.Conn) error
	// hint, if set, says how to use the address.
	hint func(addr string) string
}

func (a *app) databasesProxy() *cobra.Command {
	return a.proxyCmd(&cobra.Command{
		Use:     "database <name>",
		Aliases: []string{"databases", "db"},
		Short:   "Reach a database from this computer",
		Long: `Open a port on this computer that leads to a database, until you press Ctrl-C.
Any Postgres client can use it. Only programs on this computer can connect, and
they still need the database's username and password, which
'get database <database> --show-secrets' prints.

With --json, prints the host and port as JSON once it's ready.`,
		Example: "  tysoncloud proxy database primary\n  tysoncloud proxy database primary --port 5433",
	}, "local port, or 0 for any free one (default the database's own port)",
		func(ctx context.Context, ref string) (proxyTarget, error) {
			client, found, err := a.findDatabase(ctx, ref)
			if err != nil {
				return proxyTarget{}, err
			}
			d, err := client.Database(ctx, found.ID)
			if err != nil {
				return proxyTarget{}, err
			}
			return proxyTarget{
				name: fmt.Sprintf("database %q", d.Name),
				port: d.Port,
				connect: func(ctx context.Context, conn net.Conn) error {
					return client.ProxyDatabase(ctx, found.ProjectID, d.ID, conn)
				},
				hint: func(addr string) string { return postgresURL(d, addr) },
			}, nil
		})
}

const serviceProxyHelp = `Open a port on this computer that leads straight to a service, until you press
Ctrl-C. It skips the public domain, and works for services that don't speak HTTP.
Only programs on this computer can connect.

With --json, prints the host and port as JSON once it's ready.`

const serviceProxyPort = "local port, or 0 for any free one (default the service's own port, plus 8000 if it's below 1024)"

func (a *app) servicesProxy() *cobra.Command {
	return a.proxyCmd(&cobra.Command{
		Use:     "service <name>",
		Aliases: []string{"services"},
		Short:   "Reach a service's port from this computer",
		Long:    serviceProxyHelp,
		Example: "  tysoncloud proxy service web\n  tysoncloud proxy service web --port 9000",
	}, serviceProxyPort,
		func(ctx context.Context, ref string) (proxyTarget, error) {
			client, s, err := a.findService(ctx, ref)
			return proxyTarget{
				name: fmt.Sprintf("service %q", s.Name),
				port: s.Port,
				connect: func(ctx context.Context, conn net.Conn) error {
					return client.ProxyService(ctx, s.ProjectID, s.ID, conn)
				},
			}, err
		})
}

func (a *app) githubProxy() *cobra.Command {
	return a.proxyCmd(&cobra.Command{
		Use:     "service <name>",
		Aliases: []string{"services"},
		Short:   "Reach a GitHub service's port from this computer",
		Long:    serviceProxyHelp,
		Example: "  tysoncloud proxy github service web\n  tysoncloud proxy github service web --port 9000",
	}, serviceProxyPort,
		func(ctx context.Context, ref string) (proxyTarget, error) {
			client, s, err := a.findGithubService(ctx, ref)
			return proxyTarget{
				name: fmt.Sprintf("service %q", s.Name),
				port: s.Port,
				connect: func(ctx context.Context, conn net.Conn) error {
					return client.ProxyGithubService(ctx, s.ProjectID, s.ID, conn)
				},
			}, err
		})
}

func (a *app) proxyCmd(cmd *cobra.Command, portHelp string, find func(ctx context.Context, ref string) (proxyTarget, error)) *cobra.Command {
	var port int
	cmd.Args = cobra.ExactArgs(1)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		chosen := cmd.Flags().Changed("port")
		if chosen && (port < 0 || port > 65535) {
			return errors.New("--port must be between 0 and 65535")
		}
		target, err := find(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		if !chosen {
			port = localPort(target.port)
		}

		ln, err := net.Listen("tcp", net.JoinHostPort(proxyHost, strconv.Itoa(port)))
		switch {
		case errors.Is(err, syscall.EADDRINUSE):
			return fmt.Errorf("port %d is already in use on this computer; choose another with --port, or use --port 0 for any free one", port)
		case errors.Is(err, syscall.EACCES):
			return fmt.Errorf("you don't have permission to use port %d on this computer; choose one above 1023 with --port", port)
		case err != nil:
			return err
		}
		defer ln.Close()

		addr := ln.Addr().(*net.TCPAddr)
		a.message("Forwarding %s to %s. Press Ctrl-C to stop.", addr, target.name)
		if target.hint != nil {
			if hint := target.hint(addr.String()); hint != "" {
				a.message("Connect to %s", hint)
			}
		}
		if a.json {
			if err := output.JSON(a.out, map[string]any{"host": proxyHost, "port": addr.Port}); err != nil {
				return err
			}
		}
		return a.serveProxy(cmd.Context(), target, ln)
	}
	cmd.Flags().IntVar(&port, "port", 0, portHelp)
	a.environmentFlag(cmd)
	return cmd
}

// localPort avoids ports that need administrator rights: 80 becomes 8080.
func localPort(port int) int {
	if port > 0 && port < 1024 {
		return port + 8000
	}
	return port
}

func postgresURL(d api.Database, addr string) string {
	user, name := d.Env["username"], d.Env["dbname"]
	if d.Engine != "postgres" || user == "" || name == "" {
		return ""
	}
	u := url.URL{Scheme: "postgres", User: url.User(user), Host: addr, Path: "/" + name}
	return u.String()
}

// serveProxy gives every local connection its own tunnel. One failing doesn't
// stop the others, since most clients reconnect by themselves.
func (a *app) serveProxy(ctx context.Context, target proxyTarget, ln net.Listener) error {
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
			if err := target.connect(ctx, conn); err != nil && ctx.Err() == nil {
				printing.Lock()
				defer printing.Unlock()
				a.message("Connection failed: %v", err)
			}
		})
	}
}
