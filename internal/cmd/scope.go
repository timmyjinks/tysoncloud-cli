package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

// fetches is how many reads run at once; the API limits the rate of requests.
const fetches = 4

// scope is what -A and -E widen a command to.
type scope struct{ allProjects, allEnvironments bool }

func (s *scope) projectsFlag(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&s.allProjects, "all-projects", "A", false, "show every project")
}

func (s *scope) flags(cmd *cobra.Command) {
	s.projectsFlag(cmd)
	cmd.Flags().BoolVarP(&s.allEnvironments, "all-environments", "E", false, "show every environment, previews included")
}

func (s scope) widened() bool { return s.allProjects || s.allEnvironments }

// check rejects arguments that contradict each other, before anything is sent.
// -A and -E do override the environment variables and the default project.
func (s scope) check(cmd *cobra.Command, args []string) error {
	changed := cmd.Flags().Changed
	switch {
	case s.widened() && len(args) > 0:
		return errors.New("a name can't be used with -A or -E")
	case s.allProjects && changed("project"):
		return errors.New("-A and --project can't be used together")
	case s.allEnvironments && changed("environment"):
		return errors.New("-E and --environment can't be used together")
	}
	return nil
}

// unlessWidened suggests no names once -A or -E rules them out.
func (s *scope) unlessWidened(complete cobra.CompletionFunc) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if s.widened() {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return complete(cmd, args, toComplete)
	}
}

// columns puts the ones that -A and -E add in front of cells.
func (s scope) columns(project, environment string, cells []string) []string {
	var out []string
	if s.allProjects {
		out = append(out, project)
	}
	if s.allEnvironments {
		out = append(out, environment)
	}
	return append(out, cells...)
}

// place is a project and one of its environments, which is production if empty.
type place struct {
	project     api.Project
	environment api.Environment
}

func (p place) environmentName() string {
	if p.environment.ID == "" {
		return "production"
	}
	return p.environment.Name
}

// scopeProjects returns every project with -A, and otherwise the selected one.
func (a *app) scopeProjects(ctx context.Context, s scope) (*api.Client, []api.Project, error) {
	if !s.allProjects {
		client, project, err := a.inProject(ctx)
		return client, []api.Project{project}, err
	}
	client, err := a.client()
	if err != nil {
		return nil, nil, err
	}
	projects, err := client.Projects(ctx)
	return client, projects, err
}

// places returns where to read from, in the API's order. Without -A or -E that
// is the selected project and environment.
func (a *app) places(ctx context.Context, s scope) (*api.Client, []place, error) {
	if !s.widened() {
		client, project, err := a.inEnvironment(ctx)
		return client, []place{{project, a.env}}, err
	}
	client, projects, err := a.scopeProjects(ctx, s)
	if err != nil {
		return nil, nil, err
	}

	ref := a.environmentRef()
	var places []place
	// Production needs no look at the environments, so -A alone also works on an
	// API that predates them.
	if !s.allEnvironments && ref == "" {
		for _, p := range projects {
			places = append(places, place{project: p})
		}
		return client, places, nil
	}

	environments, err := inEach(ctx, projects, projectName, func(ctx context.Context, p api.Project) ([]api.Environment, error) {
		return client.Environments(ctx, p.ID)
	})
	if err != nil {
		return nil, nil, err
	}
	for i, p := range projects {
		if s.allEnvironments {
			for _, e := range environments[i] {
				places = append(places, place{p, e})
			}
			continue
		}
		e, err := resolve("environment", ref, environments[i], environmentKey)
		switch {
		case errors.As(err, new(*notFoundError)): // not every project has it
		case err != nil:
			return nil, nil, errorIn(p.Name, err)
		default:
			places = append(places, place{p, e})
		}
	}
	if !s.allEnvironments && len(places) == 0 {
		return nil, nil, fmt.Errorf("%w in any project", &notFoundError{"environment", ref})
	}
	return client, places, nil
}

func projectName(p api.Project) string { return p.Name }

func errorIn(project string, err error) error {
	return fmt.Errorf("project %q: %w", project, err)
}

// inEach reads from each of from, a few at a time, and returns the results in
// the same order. It stops at the first error.
func inEach[F, T any](ctx context.Context, from []F, project func(F) string, read func(context.Context, F) (T, error)) ([]T, error) {
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(fetches)
	found := make([]T, len(from))
	for i, f := range from {
		group.Go(func() error {
			result, err := read(groupCtx, f)
			if err != nil {
				return errorIn(project(f), err)
			}
			found[i] = result
			return nil
		})
	}
	err := group.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err() // Ctrl-C, which run reports only if it's unwrapped
	}
	return found, err
}

// readPlaces reads from each place. With only one there is no project to name in
// an error.
func readPlaces[T any](ctx context.Context, s scope, places []place, read func(context.Context, place) (T, error)) ([]T, error) {
	if !s.widened() {
		result, err := read(ctx, places[0])
		return []T{result}, err
	}
	return inEach(ctx, places, func(p place) string { return p.project.Name }, read)
}

// scoped is an item and where it was found.
type scoped[T any] struct {
	item                 T
	project, environment string
}

// MarshalJSON adds the names of the project and environment to the item's own
// fields.
func (s scoped[T]) MarshalJSON() ([]byte, error) {
	item, err := encode(s.item)
	if err != nil {
		return nil, err
	}
	where, err := encode(struct {
		Project     string `json:"project"`
		Environment string `json:"environment,omitempty"`
	}{s.project, s.environment})
	if err != nil {
		return nil, err
	}
	// Join the two objects, which keeps the fields in their order.
	item = append(bytes.TrimSuffix(item, []byte("}")), ',')
	return append(item, where[1:]...), nil
}

// encode is json.Marshal without HTML escaping, like output.JSON.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

// scopedItems flattens what was found in each place.
func scopedItems[T any](places []place, found [][]T) []scoped[T] {
	var out []scoped[T]
	for i, p := range places {
		for _, item := range found[i] {
			out = append(out, scoped[T]{item, p.project.Name, p.environmentName()})
		}
	}
	return out
}

// asJSON is what --json prints: the items as they are, with where they were
// found added if the scope is wider than one place.
func asJSON[T any](s scope, items []scoped[T]) any {
	if s.widened() {
		return append([]scoped[T]{}, items...)
	}
	plain := make([]T, len(items))
	for i, item := range items {
		plain[i] = item.item
	}
	return plain
}

// scopedTable is table with the columns or fields that the scope adds.
func scopedTable[T any](a *app, s scope, items []scoped[T], headers []string, row func(T) []string) error {
	if a.json {
		return output.JSON(a.out, asJSON(s, items))
	}
	rows := make([][]string, len(items))
	for i, item := range items {
		rows[i] = s.columns(item.project, item.environment, row(item.item))
	}
	return output.Table(a.out, s.columns("PROJECT", "ENVIRONMENT", headers), rows)
}

// getCmd completes cmd, which lists one kind of thing in the scope, or shows the
// one named.
func getCmd[T any](a *app, cmd *cobra.Command, complete cobra.CompletionFunc,
	list func(c *api.Client, ctx context.Context, project, environment string) ([]T, error),
	headers []string, row func(T) []string,
	show func(ctx context.Context, ref string, secrets bool) error,
) *cobra.Command {
	var s scope
	var secrets bool
	cmd.Args = cobra.MaximumNArgs(1)
	cmd.ValidArgsFunction = s.unlessWidened(complete)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := s.check(cmd, args); err != nil {
			return err
		}
		if len(args) == 1 {
			return show(cmd.Context(), args[0], secrets)
		}
		if secrets {
			return errors.New("--show-secrets needs a name")
		}
		client, places, err := a.places(cmd.Context(), s)
		if err != nil {
			return err
		}
		found, err := readPlaces(cmd.Context(), s, places, func(ctx context.Context, p place) ([]T, error) {
			return list(client, ctx, p.project.ID, p.environment.ID)
		})
		if err != nil {
			return err
		}
		return scopedTable(a, s, scopedItems(places, found), headers, row)
	}
	s.flags(cmd)
	showSecretsFlag(cmd, &secrets)
	return cmd
}

func (a *app) getAll() *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "all",
		Short: "List services, GitHub services and databases together",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := s.check(cmd, args); err != nil {
				return err
			}
			client, places, err := a.places(cmd.Context(), s)
			if err != nil {
				return err
			}
			found, err := readPlaces(cmd.Context(), s, places, func(ctx context.Context, p place) (contents, error) {
				return readContents(ctx, client, p.project.ID, p.environment.ID)
			})
			if err != nil {
				return err
			}

			if a.json {
				services := make([][]api.Service, len(found))
				github := make([][]api.GithubService, len(found))
				databases := make([][]api.Database, len(found))
				for i, c := range found {
					services[i], github[i], databases[i] = c.Services, c.GithubServices, c.Databases
				}
				return output.JSON(a.out, struct {
					Services       any `json:"services"`
					GithubServices any `json:"github_services"`
					Databases      any `json:"databases"`
				}{
					asJSON(s, scopedItems(places, services)),
					asJSON(s, scopedItems(places, github)),
					asJSON(s, scopedItems(places, databases)),
				})
			}
			var rows [][]string
			for i, p := range places {
				for _, row := range found[i].rows() {
					rows = append(rows, s.columns(p.project.Name, p.environmentName(), row))
				}
			}
			return output.Table(a.out, s.columns("PROJECT", "ENVIRONMENT", contentHeaders), rows)
		},
	}
	s.flags(cmd)
	return cmd
}
