package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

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

// place is a project and one of its environments, with what's in it.
type place struct {
	project     api.Project
	environment api.Environment
	contents    contents
}

// places reads everything in the scope with one request, in the API's order.
func (a *app) places(ctx context.Context, s scope) ([]place, error) {
	var project, hint string
	if !s.allProjects {
		var err error
		if project, hint, err = projectRef(a.project); err != nil {
			return nil, err
		}
	}
	environment := ""
	if !s.allEnvironments {
		environment = cmp.Or(a.environmentRef(), "production")
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	all, err := client.Overview(ctx, project, environment)
	if err != nil {
		return nil, err
	}

	projects := all.Projects
	if !s.allProjects {
		selected, err := resolveProject(project, hint, projects)
		if err != nil {
			return nil, err
		}
		projects = []api.Project{selected}
	}
	environments := map[string][]api.Environment{}
	for _, e := range all.Environments {
		environments[e.ProjectID] = append(environments[e.ProjectID], e)
	}
	in := map[string]*contents{}
	at := func(environment string) *contents {
		if in[environment] == nil {
			in[environment] = &contents{}
		}
		return in[environment]
	}
	for _, item := range all.Services {
		c := at(item.EnvironmentID)
		c.Services = append(c.Services, item)
	}
	for _, item := range all.GithubServices {
		c := at(item.EnvironmentID)
		c.GithubServices = append(c.GithubServices, item)
	}
	for _, item := range all.Databases {
		c := at(item.EnvironmentID)
		c.Databases = append(c.Databases, item)
	}

	var places []place
	for _, p := range projects {
		found := environments[p.ID]
		if !s.allEnvironments {
			e, err := resolve("environment", environment, found, environmentKey)
			switch {
			case err == nil:
				found = []api.Environment{e}
			case s.allProjects && errors.As(err, new(*notFoundError)): // not every project has it
				found = nil
			default:
				return nil, err
			}
		}
		for _, e := range found {
			places = append(places, place{p, e, *at(e.ID)})
		}
	}
	if len(places) == 0 && a.environmentRef() != "" && !s.allEnvironments {
		return nil, fmt.Errorf("%w in any project", &notFoundError{"environment", environment})
	}
	return places, nil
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

// scopedItems takes one kind of thing out of each place.
func scopedItems[T any](places []place, of func(contents) []T) []scoped[T] {
	var out []scoped[T]
	for _, p := range places {
		for _, item := range of(p.contents) {
			out = append(out, scoped[T]{item, p.project.Name, p.environment.Name})
		}
	}
	return out
}

func servicesIn(c contents) []api.Service             { return c.Services }
func githubServicesIn(c contents) []api.GithubService { return c.GithubServices }
func databasesIn(c contents) []api.Database           { return c.Databases }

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
// one named. A single environment is listed with list, which every version of the
// API has, and anything wider with of.
func getCmd[T any](a *app, cmd *cobra.Command, complete cobra.CompletionFunc,
	list func(c *api.Client, ctx context.Context, project, environment string) ([]T, error), of func(contents) []T,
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
		if s.widened() {
			places, err := a.places(cmd.Context(), s)
			if err != nil {
				return err
			}
			return scopedTable(a, s, scopedItems(places, of), headers, row)
		}
		client, project, err := a.inEnvironment(cmd.Context())
		if err != nil {
			return err
		}
		found, err := list(client, cmd.Context(), project.ID, a.env.ID)
		if err != nil {
			return err
		}
		items := make([]scoped[T], len(found))
		for i, item := range found {
			items[i].item = item
		}
		return scopedTable(a, s, items, headers, row)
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
			places, err := a.places(cmd.Context(), s)
			if err != nil {
				return err
			}

			if a.json {
				return output.JSON(a.out, struct {
					Services       any `json:"services"`
					GithubServices any `json:"github_services"`
					Databases      any `json:"databases"`
				}{
					asJSON(s, scopedItems(places, servicesIn)),
					asJSON(s, scopedItems(places, githubServicesIn)),
					asJSON(s, scopedItems(places, databasesIn)),
				})
			}
			var rows [][]string
			for _, p := range places {
				for _, row := range p.contents.rows() {
					rows = append(rows, s.columns(p.project.Name, p.environment.Name, row))
				}
			}
			return output.Table(a.out, s.columns("PROJECT", "ENVIRONMENT", contentHeaders), rows)
		},
	}
	s.flags(cmd)
	return cmd
}
