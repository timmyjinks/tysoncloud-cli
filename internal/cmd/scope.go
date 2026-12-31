package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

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

// services reads the services in the scope with one request, in the API's order.
// Naming a project by anything but its ID takes another one. With -A, kind leaves
// out the other kinds unless it's empty.
func (a *app) services(ctx context.Context, s scope, kind string) ([]api.ServiceItem, error) {
	environment := ""
	if !s.allEnvironments {
		environment = cmp.Or(a.environmentRef(), "production")
	}
	if !s.allProjects {
		return a.projectServices(ctx, environment)
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	items, err := client.AllServices(ctx, kind, environment)
	if err != nil || len(items) > 0 || a.environmentRef() == "" || s.allEnvironments {
		return items, err
	}
	// Nothing in that environment, unless no project has it.
	environments, err := client.AllEnvironments(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range environments {
		if e.ID == environment || e.Name == environment {
			return items, nil
		}
	}
	return nil, fmt.Errorf("%w in any project", &notFoundError{"environment", environment})
}

var idFormat = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

func (a *app) projectServices(ctx context.Context, environment string) ([]api.ServiceItem, error) {
	ref, hint, err := projectRef(a.project)
	if err != nil {
		return nil, err
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	id := ref
	if !idFormat.MatchString(ref) {
		project, err := findProject(ctx, client, ref)
		if err != nil {
			return nil, err
		}
		id = project.ID
	}
	items, err := client.ProjectServices(ctx, id, environment)
	if !api.IsNotFound(err) {
		return items, err
	}

	// Find out what is missing: the project or the environment.
	projects, listErr := client.Projects(ctx)
	if listErr != nil {
		return nil, listErr
	}
	project, missing := resolveProject(ref, hint, projects)
	if missing != nil {
		return nil, missing
	}
	if project.ID != id { // its name looks like an ID
		if items, err = client.ProjectServices(ctx, project.ID, environment); !api.IsNotFound(err) {
			return items, err
		}
	}
	if environment != "" {
		if _, missing := findEnvironment(ctx, client, project.ID, environment); missing != nil {
			return nil, missing
		}
	}
	return nil, err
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

// scopedItems takes the services of one kind out of items.
func scopedItems[T any](items []api.ServiceItem, kind string, of func(api.ServiceItem) T) []scoped[T] {
	var out []scoped[T]
	for _, item := range items {
		if item.Kind == kind {
			out = append(out, scoped[T]{of(item), item.ProjectName, item.EnvironmentName})
		}
	}
	return out
}

func dockerOf(i api.ServiceItem) api.Service       { return i.Docker }
func githubOf(i api.ServiceItem) api.GithubService { return i.Github }
func databaseOf(i api.ServiceItem) api.Database    { return i.Database }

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
// kind has, and anything wider together with the other kinds.
func getCmd[T any](a *app, cmd *cobra.Command, complete cobra.CompletionFunc,
	list func(c *api.Client, ctx context.Context, project, environment string) ([]T, error), kind string, of func(api.ServiceItem) T,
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
			items, err := a.services(cmd.Context(), s, kind)
			if err != nil {
				return err
			}
			return scopedTable(a, s, scopedItems(items, kind, of), headers, row)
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
			items, err := a.services(cmd.Context(), s, "")
			if err != nil {
				return err
			}

			if a.json {
				return output.JSON(a.out, struct {
					Services       any `json:"services"`
					GithubServices any `json:"github_services"`
					Databases      any `json:"databases"`
				}{
					asJSON(s, scopedItems(items, api.KindDocker, dockerOf)),
					asJSON(s, scopedItems(items, api.KindGithub, githubOf)),
					asJSON(s, scopedItems(items, api.KindDatabase, databaseOf)),
				})
			}
			var rows [][]string
			for _, item := range items {
				if row := itemRow(item); row != nil {
					rows = append(rows, s.columns(item.ProjectName, item.EnvironmentName, row))
				}
			}
			return output.Table(a.out, s.columns("PROJECT", "ENVIRONMENT", contentHeaders), rows)
		},
	}
	s.flags(cmd)
	return cmd
}
