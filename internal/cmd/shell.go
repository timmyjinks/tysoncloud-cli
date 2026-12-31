package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
)

const shellHelp = `Open a shell in the service's running container, or run one command there and
exit with its exit code. The container has to have a shell, or the command.

This isn't the SSH protocol, so scp, rsync and editors can't connect through it.
What you change in the container is lost when it restarts, except on a volume.`

// exitError ends the CLI with a command's own exit code and prints nothing.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

type shellFunc func(ctx context.Context, opts api.ShellOptions) (int, error)

func shellCmd(parent string, open func(ctx context.Context, ref string) (shellFunc, error), a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "service <name> [-- command...]",
		Aliases: []string{"services"},
		Short:   "Open a shell in a service's container",
		Long:    shellHelp,
		Example: fmt.Sprintf("  tysoncloud %[1]s web\n  tysoncloud %[1]s web -- ls -la /data", parent),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 && cmd.ArgsLenAtDash() != 1 {
				return fmt.Errorf("put -- before the command to run, like `%s web -- ls`", cmd.CommandPath())
			}
			return cobra.MinimumNArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			run, err := open(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			code, err := a.runShell(cmd.Context(), args[1:], run)
			if err != nil {
				return err
			}
			if code != 0 {
				return exitError(code)
			}
			return nil
		},
	}
	a.environmentFlag(cmd)
	return cmd
}

func (a *app) servicesSSH() *cobra.Command {
	return shellCmd("ssh service", func(ctx context.Context, ref string) (shellFunc, error) {
		client, s, err := a.findService(ctx, ref)
		return func(ctx context.Context, opts api.ShellOptions) (int, error) {
			return client.ServiceShell(ctx, s.ProjectID, s.ID, opts)
		}, err
	}, a)
}

func (a *app) githubSSH() *cobra.Command {
	return shellCmd("ssh github service", func(ctx context.Context, ref string) (shellFunc, error) {
		client, s, err := a.findGithubService(ctx, ref)
		return func(ctx context.Context, opts api.ShellOptions) (int, error) {
			return client.GithubServiceShell(ctx, s.ProjectID, s.ID, opts)
		}, err
	}, a)
}

// runShell uses a remote terminal when both ends here are one, so pipes and
// redirects get clean output.
func (a *app) runShell(ctx context.Context, command []string, run shellFunc) (int, error) {
	opts := api.ShellOptions{Command: command, Stdin: a.in, Stdout: a.out, Stderr: a.err}
	in, inOK := a.in.(*os.File)
	out, outOK := a.out.(*os.File)
	if !inOK || !outOK || !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return run(ctx, opts)
	}

	opts.TTY, opts.Term, opts.Size = true, os.Getenv("TERM"), terminalSize(out)
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return 0, err
	}
	defer func() { _ = term.Restore(int(in.Fd()), state) }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opts.Resize = watchSize(ctx, out, opts.Size)
	return run(ctx, opts)
}

func terminalSize(f *os.File) api.TerminalSize {
	cols, rows, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return api.TerminalSize{Cols: 80, Rows: 24}
	}
	return api.TerminalSize{Cols: cols, Rows: rows}
}

// watchSize polls, because Windows has no signal for a resize.
func watchSize(ctx context.Context, f *os.File, last api.TerminalSize) <-chan api.TerminalSize {
	sizes := make(chan api.TerminalSize)
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			size := terminalSize(f)
			if size == last {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case sizes <- size:
				last = size
			}
		}
	}()
	return sizes
}
