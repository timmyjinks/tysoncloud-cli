// Package cmd implements the tysoncloud command line.
package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/auth"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
	"github.com/timmyjinks/tysoncloud-cli/internal/update"
)

// app carries the streams and global flags shared by every command.
type app struct {
	in          io.Reader
	out         io.Writer // data
	err         io.Writer // messages
	interactive bool
	openBrowser func(string) error
	updater     update.Updater

	apiURL  string
	project string
	json    bool

	environment string          // the --environment flag
	env         api.Environment // what inEnvironment selected; empty for production by default
}

// Main runs the CLI and returns its exit code.
func Main(ctx context.Context, args []string) int {
	a := &app{
		in:          os.Stdin,
		out:         os.Stdout,
		err:         os.Stderr,
		interactive: term.IsTerminal(int(os.Stdin.Fd())),
		openBrowser: openBrowser,
		updater:     update.New(),
	}
	return a.run(ctx, args)
}

func (a *app) run(ctx context.Context, args []string) int {
	root := a.rootCmd()
	root.SetArgs(args)
	root.SetIn(a.in)
	root.SetOut(a.out)
	root.SetErr(a.err)

	err := root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	if err == context.Canceled { // unwrapped: nothing worth adding
		fmt.Fprintln(a.err, "Interrupted.")
		return 130
	}
	if code, ok := err.(exitError); ok {
		return int(code)
	}
	fmt.Fprintf(a.err, "Error: %s\n", err)
	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		for _, issue := range apiErr.Issues {
			a.issue(issue.Line, issue.Message)
		}
	}
	return 1
}

func (a *app) issue(line int, message string) {
	if line > 0 {
		message = fmt.Sprintf("line %d: %s", line, message)
	}
	fmt.Fprintf(a.err, "  %s\n", message)
}

func (a *app) rootCmd() *cobra.Command {
	root := group("tysoncloud", "Deploy and manage services on TYSONCLOUD",
		append(a.verbCmds(), a.configCmd(), a.updateCmd())...,
	)
	root.Version = config.Version
	root.SilenceUsage = true
	root.SilenceErrors = true

	flags := root.PersistentFlags()
	flags.StringVar(&a.apiURL, "api-url", "", "API URL (default $"+config.EnvAPIURL+" or "+config.DefaultAPIURL+")")
	flags.StringVarP(&a.project, "project", "p", "", "project name or ID (default $"+config.EnvProject+" or the one set by 'use project')")
	flags.BoolVar(&a.json, "json", false, "print JSON")
	_ = root.RegisterFlagCompletionFunc("project", a.completeProjectFlag)
	root.CompletionOptions.SetDefaultShellCompDirective(cobra.ShellCompDirectiveNoFileComp)
	return root
}

// group is a command that only holds subcommands. Unlike a bare cobra command,
// it fails on an unknown subcommand.
func group(use, short string, subs ...*cobra.Command) *cobra.Command {
	c := &cobra.Command{
		Use:   use,
		Short: short,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown command %q for %q; see `%s --help`", args[0], cmd.CommandPath(), cmd.CommandPath())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	c.AddCommand(subs...)
	return c
}

func (a *app) message(format string, args ...any) {
	fmt.Fprintf(a.err, format+"\n", args...)
}

func (a *app) store() (*auth.Store, error) {
	dir, err := config.Dir()
	if err != nil {
		return nil, err
	}
	return auth.NewStore(dir, func(msg string) { a.message("Warning: %s", msg) }), nil
}

func envToken() string { return strings.TrimSpace(os.Getenv(config.EnvToken)) }

func (a *app) tokens() (api.TokenSource, error) {
	if token := envToken(); token != "" {
		return auth.StaticToken{
			Value:    token,
			Rejected: fmt.Errorf("the API rejected %s; it may have expired. Set a new one, or unset it to use `tysoncloud auth login`", config.EnvToken),
		}, nil
	}
	store, err := a.store()
	if err != nil {
		return nil, err
	}
	return auth.StoredTokens{Store: store}, nil
}

func (a *app) resolvedAPIURL() (string, error) {
	raw := a.apiURL
	if raw == "" {
		raw = os.Getenv(config.EnvAPIURL)
	}
	if raw == "" {
		raw = config.DefaultAPIURL
	}
	u, err := config.CheckURL(raw)
	if err != nil {
		return "", fmt.Errorf("API URL: %w", err)
	}
	return u, nil
}

func (a *app) client() (*api.Client, error) {
	tokens, err := a.tokens()
	if err != nil {
		return nil, err
	}
	return a.clientWith(tokens)
}

func (a *app) clientWith(tokens api.TokenSource) (*api.Client, error) {
	u, err := a.resolvedAPIURL()
	if err != nil {
		return nil, err
	}
	return api.New(u, tokens), nil
}

// inProject returns a client and the selected project.
func (a *app) inProject(ctx context.Context) (*api.Client, api.Project, error) {
	client, err := a.client()
	if err != nil {
		return nil, api.Project{}, err
	}
	project, err := a.selectedProject(ctx, client)
	return client, project, err
}

func (a *app) selectedProject(ctx context.Context, client *api.Client) (api.Project, error) {
	ref, hint, err := a.projectRef()
	if err != nil {
		return api.Project{}, err
	}
	projects, err := client.Projects(ctx)
	if err != nil {
		return api.Project{}, err
	}
	return resolveProject(ref, hint, projects)
}

// projectRef is the project asked for with --project, or else the selected one. hint
// ends the error for one that doesn't exist.
func (a *app) projectRef() (ref, hint string, err error) {
	if ref = cmp.Or(a.project, os.Getenv(config.EnvProject)); ref != "" {
		return ref, "", nil
	}
	settings, err := config.LoadSettings()
	if err != nil {
		return "", "", err
	}
	if settings.DefaultProject == nil {
		return "", "", fmt.Errorf("no project selected; pass --project, set %s, or run `tysoncloud use project <project>`", config.EnvProject)
	}
	return settings.DefaultProject.ID, fmt.Sprintf("; your default project (%s) may be gone, so pick another with `tysoncloud use project`", settings.DefaultProject.Name), nil
}

func resolveProject(ref, hint string, projects []api.Project) (api.Project, error) {
	project, err := resolve("project", ref, projects, projectKey)
	if hint != "" && errors.As(err, new(*notFoundError)) {
		return project, fmt.Errorf("%w%s", err, hint)
	}
	return project, err
}

func findProject(ctx context.Context, client *api.Client, ref string) (api.Project, error) {
	projects, err := client.Projects(ctx)
	if err != nil {
		return api.Project{}, err
	}
	return resolve("project", ref, projects, projectKey)
}

type notFoundError struct{ kind, ref string }

func (e *notFoundError) Error() string { return fmt.Sprintf("no %s named %q", e.kind, e.ref) }

// key gives a resource's ID and name.
type key[T any] func(T) (id, name string)

func projectKey(p api.Project) (string, string)         { return p.ID, p.Name }
func serviceKey(s api.Service) (string, string)         { return s.ID, s.Name }
func githubKey(s api.GithubService) (string, string)    { return s.ID, s.Name }
func databaseKey(d api.Database) (string, string)       { return d.ID, d.Name }
func environmentKey(e api.Environment) (string, string) { return e.ID, e.Name }

// resolve finds an item by exact ID, or else by exact name.
func resolve[T any](kind, ref string, items []T, k key[T]) (T, error) {
	var zero T
	var matches []T
	var ids []string
	for _, item := range items {
		id, name := k(item)
		if id == ref {
			return item, nil
		}
		if name == ref {
			matches = append(matches, item)
			ids = append(ids, id)
		}
	}
	switch len(matches) {
	case 0:
		return zero, &notFoundError{kind, ref}
	case 1:
		return matches[0], nil
	}
	return zero, fmt.Errorf("more than one %s is named %q; use an ID instead: %s", kind, ref, strings.Join(ids, ", "))
}

// create runs post and reports the new item's ID, which the API doesn't return,
// by comparing the list before and after. The ID goes to stdout for scripts. check
// looks at the new item, after the ID is printed.
func create[T any](a *app, kind, name string, list func() ([]T, error), k key[T], post func() error, check func(T) error) error {
	before, err := list()
	if err != nil {
		return err
	}
	if err := post(); err != nil {
		return err
	}
	a.message("Created %s %q.", kind, name)

	known := map[string]bool{}
	for _, item := range before {
		id, _ := k(item)
		known[id] = true
	}
	after, err := list()
	if err != nil {
		a.message("Its ID couldn't be looked up: %v", err)
		return nil
	}
	var added []T
	for _, item := range after {
		if id, n := k(item); !known[id] && n == name {
			added = append(added, item)
		}
	}
	if len(added) != 1 {
		a.message("Its ID couldn't be determined; list the %ss to find it.", kind)
		return nil
	}
	id, _ := k(added[0])
	if err := a.created(added[0], id); err != nil || check == nil {
		return err
	}
	return check(added[0])
}

func (a *app) created(item any, id string) error {
	if a.json {
		return output.JSON(a.out, item)
	}
	_, err := fmt.Fprintln(a.out, id)
	return err
}

// confirm asks before something destructive or bulky.
func (a *app) confirm(yes bool, question string) error {
	if yes {
		return nil
	}
	if !a.interactive {
		return output.ErrNoTerminal
	}
	return output.Confirm(a.in, a.err, question)
}

func yesFlag(cmd *cobra.Command, yes *bool) {
	cmd.Flags().BoolVarP(yes, "yes", "y", false, "don't ask for confirmation")
}

// table prints items as JSON or as a table.
func table[T any](a *app, items []T, headers []string, row func(T) []string) error {
	if a.json {
		return output.JSON(a.out, items)
	}
	rows := make([][]string, len(items))
	for i, item := range items {
		rows[i] = row(item)
	}
	return output.Table(a.out, headers, rows)
}

func requireName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("the name can't be empty")
	}
	return nil
}

func requirePort(port int) error {
	if port < 1 || port > 65535 {
		return errors.New("--port must be between 1 and 65535")
	}
	return nil
}
