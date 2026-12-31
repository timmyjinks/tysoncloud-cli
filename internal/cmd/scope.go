package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

// scopeFlags are -A and -E, which widen a command to more than one place.
type scopeFlags struct{ allProjects, allEnvironments bool }

func (s *scopeFlags) register(cmd *cobra.Command, environments bool) {
	cmd.Flags().BoolVarP(&s.allProjects, "all-projects", "A", false, "show every project")
	if environments {
		cmd.Flags().BoolVarP(&s.allEnvironments, "all-environments", "E", false, "show every environment, previews included")
	}
}

func (s scopeFlags) widened() bool { return s.allProjects || s.allEnvironments }

// check rejects arguments that contradict each other, before anything is sent.
// -A and -E do override the environment variables and the default project.
func (s scopeFlags) check(cmd *cobra.Command, args []string) error {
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

// columns puts the ones that -A and -E add in front of cells.
func (s scopeFlags) columns(project, environment string, cells []string) []string {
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
func (a *app) services(ctx context.Context, scope scopeFlags, kind string) ([]api.ServiceItem, error) {
	environment := ""
	if !scope.allEnvironments {
		environment = cmp.Or(a.environmentRef(), "production")
	}
	if !scope.allProjects {
		return a.projectServices(ctx, environment)
	}
	client, err := a.client()
	if err != nil {
		return nil, err
	}
	items, err := client.AllServices(ctx, kind, environment)
	if err != nil || len(items) > 0 || a.environmentRef() == "" || scope.allEnvironments {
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
	ref, hint, err := a.projectRef()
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

type scopedService struct {
	api.Service
	Project     string `json:"project"`
	Environment string `json:"environment"`
}

type scopedGithubService struct {
	api.GithubService
	Project     string `json:"project"`
	Environment string `json:"environment"`
}

type scopedDatabase struct {
	api.Database
	Project     string `json:"project"`
	Environment string `json:"environment"`
}

func scopedServices(items []api.ServiceItem) []scopedService {
	services := []scopedService{}
	for _, item := range items {
		if item.Kind == api.KindDocker {
			services = append(services, scopedService{item.Service(), item.ProjectName, item.EnvironmentName})
		}
	}
	return services
}

func scopedGithubServices(items []api.ServiceItem) []scopedGithubService {
	services := []scopedGithubService{}
	for _, item := range items {
		if item.Kind == api.KindGithub {
			services = append(services, scopedGithubService{item.GithubService(), item.ProjectName, item.EnvironmentName})
		}
	}
	return services
}

func scopedDatabases(items []api.ServiceItem) []scopedDatabase {
	databases := []scopedDatabase{}
	for _, item := range items {
		if item.Kind == api.KindDatabase {
			databases = append(databases, scopedDatabase{item.Database(), item.ProjectName, item.EnvironmentName})
		}
	}
	return databases
}

func (a *app) getAll() *cobra.Command {
	var scope scopeFlags
	cmd := &cobra.Command{
		Use:   "all",
		Short: "List services, GitHub services and databases together",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := scope.check(cmd, args); err != nil {
				return err
			}
			items, err := a.services(cmd.Context(), scope, "")
			if err != nil {
				return err
			}
			if a.json && scope.widened() {
				return output.JSON(a.out, struct {
					Services       []scopedService       `json:"services"`
					GithubServices []scopedGithubService `json:"github_services"`
					Databases      []scopedDatabase      `json:"databases"`
				}{scopedServices(items), scopedGithubServices(items), scopedDatabases(items)})
			}
			if a.json {
				services, github, databases := []api.Service{}, []api.GithubService{}, []api.Database{}
				for _, item := range items {
					switch item.Kind {
					case api.KindDocker:
						services = append(services, item.Service())
					case api.KindGithub:
						github = append(github, item.GithubService())
					case api.KindDatabase:
						databases = append(databases, item.Database())
					}
				}
				return output.JSON(a.out, struct {
					Services       []api.Service       `json:"services"`
					GithubServices []api.GithubService `json:"github_services"`
					Databases      []api.Database      `json:"databases"`
				}{services, github, databases})
			}

			var rows [][]string
			for _, item := range items {
				kind, domain := "", domainCell(item.PublicDomain, item.Public)
				switch item.Kind {
				case api.KindDocker:
					kind = "service"
				case api.KindGithub:
					kind = "GitHub service"
				case api.KindDatabase:
					kind, domain = "database", ""
				default: // newer than this version
					continue
				}
				rows = append(rows, scope.columns(item.ProjectName, item.EnvironmentName, []string{item.Name, kind, item.Status, domain, item.ID}))
			}
			return output.Table(a.out, scope.columns("PROJECT", "ENVIRONMENT", []string{"NAME", "TYPE", "STATUS", "DOMAIN", "ID"}), rows)
		},
	}
	scope.register(cmd, true)
	a.environmentFlag(cmd)
	return cmd
}
