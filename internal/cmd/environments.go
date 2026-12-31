package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

// environmentFlag adds --environment to c.
func (a *app) environmentFlag(c *cobra.Command) {
	c.PersistentFlags().StringVar(&a.environment, "environment", "", "environment name or ID, such as staging or pr-12 (default $"+config.EnvEnvironment+" or production)")
	_ = c.RegisterFlagCompletionFunc("environment", a.completeEnvironmentFlag)
}

// inEnvironment is inProject for commands with --environment. It puts the
// environment in a.env, which stays empty if none is given: the API then uses
// production, also when it predates environments.
func (a *app) inEnvironment(ctx context.Context) (*api.Client, api.Project, error) {
	client, project, err := a.inProject(ctx)
	if err != nil {
		return client, project, err
	}
	if ref := a.environmentRef(); ref != "" {
		a.env, err = findEnvironment(ctx, client, project.ID, ref)
	}
	return client, project, err
}

// environmentRef is the environment asked for, if any.
func (a *app) environmentRef() string {
	if a.environment != "" {
		return a.environment
	}
	return os.Getenv(config.EnvEnvironment)
}

func findEnvironment(ctx context.Context, client *api.Client, project, ref string) (api.Environment, error) {
	environments, err := client.Environments(ctx, project)
	if err != nil {
		return api.Environment{}, err
	}
	return resolve("environment", ref, environments, environmentKey)
}

// where completes a sentence about something in the selected environment.
func (a *app) where() string {
	if a.env.ID == "" {
		return ""
	}
	return fmt.Sprintf(" in environment %q", a.env.Name)
}

func (a *app) notFoundHere(err error) error {
	if errors.As(err, new(*notFoundError)) {
		return fmt.Errorf("%w%s", err, a.where())
	}
	return err
}

func environmentKind(e api.Environment) string {
	switch {
	case e.IsProduction():
		return "production"
	case e.IsPreview():
		return "preview"
	}
	return "custom"
}

func (a *app) getEnvironments() *cobra.Command {
	var s scope
	cmd := &cobra.Command{
		Use:   "environments [name]",
		Short: "List environments and pull request previews, or show what's in one",
		Long: `List a project's environments, or show one with its services, their domains and
its databases.

An environment is a separate copy of a project's services and databases. Every
project has production. Each open pull request on a GitHub service's repository
gets a preview, named after its number, such as pr-12. Others are yours to
create, copy and promote to production.

Other commands work on production unless you pass --environment.`,
		Example: "  tysoncloud get environments\n  tysoncloud get environment pr-12",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := s.check(cmd, args); err != nil {
				return err
			}
			if len(args) == 1 {
				return a.showEnvironment(cmd.Context(), args[0])
			}
			return a.listEnvironments(cmd.Context(), s)
		},
	}
	cmd.ValidArgsFunction = s.unlessWidened(a.completeEnvironments)
	s.projectsFlag(cmd)
	return cmd
}

func (a *app) listEnvironments(ctx context.Context, s scope) error {
	var items []scoped[api.Environment]
	if s.allProjects {
		client, err := a.client()
		if err != nil {
			return err
		}
		environments, err := client.AllEnvironments(ctx)
		if err != nil {
			return err
		}
		for _, e := range environments {
			// An environment is the item here, so only the project is added.
			items = append(items, scoped[api.Environment]{item: e.Environment, project: e.ProjectName})
		}
	} else {
		client, project, err := a.inProject(ctx)
		if err != nil {
			return err
		}
		environments, err := client.Environments(ctx, project.ID)
		if err != nil {
			return err
		}
		for _, e := range environments {
			items = append(items, scoped[api.Environment]{item: e})
		}
	}
	return scopedTable(a, s, items, []string{"NAME", "KIND", "RESOURCES", "ID"}, func(e api.Environment) []string {
		return []string{e.Name, environmentKind(e), strconv.Itoa(e.Resources), e.ID}
	})
}

// contents is what's in an environment.
type contents struct {
	Services       []api.Service       `json:"services"`
	GithubServices []api.GithubService `json:"github_services"`
	Databases      []api.Database      `json:"databases"`
}

func readContents(ctx context.Context, client *api.Client, project, environment string) (c contents, err error) {
	if c.Services, err = client.Services(ctx, project, environment); err != nil {
		return c, err
	}
	if c.GithubServices, err = client.GithubServices(ctx, project, environment); err != nil {
		return c, err
	}
	c.Databases, err = client.Databases(ctx, project, environment)
	return c, err
}

var contentHeaders = []string{"NAME", "TYPE", "STATUS", "DOMAIN", "ID"}

func (c contents) rows() [][]string {
	var rows [][]string
	for _, s := range c.Services {
		rows = append(rows, dockerRow(s))
	}
	for _, s := range c.GithubServices {
		rows = append(rows, githubRow(s))
	}
	for _, d := range c.Databases {
		rows = append(rows, databaseRow(d))
	}
	return rows
}

func dockerRow(s api.Service) []string {
	return []string{s.Name, "service", s.Status, domainCell(s.PublicDomain, s.Public), s.ID}
}

func githubRow(s api.GithubService) []string {
	return []string{s.Name, "GitHub service", s.Status, domainCell(s.PublicDomain, s.Public), s.ID}
}

func databaseRow(d api.Database) []string {
	return []string{d.Name, "database", d.Status, "", d.ID}
}

// itemRow is nil for a kind this version doesn't know.
func itemRow(i api.ServiceItem) []string {
	switch i.Kind {
	case api.KindDocker:
		return dockerRow(i.Docker)
	case api.KindGithub:
		return githubRow(i.Github)
	case api.KindDatabase:
		return databaseRow(i.Database)
	}
	return nil
}

func (a *app) showEnvironment(ctx context.Context, ref string) error {
	client, project, err := a.inProject(ctx)
	if err != nil {
		return err
	}
	environment, err := findEnvironment(ctx, client, project.ID, ref)
	if err != nil {
		return err
	}
	in, err := readContents(ctx, client, project.ID, environment.ID)
	if err != nil {
		return err
	}

	if a.json {
		return output.JSON(a.out, struct {
			api.Environment
			contents
		}{environment, in})
	}
	fields := [][2]string{{"Name", environment.Name}, {"ID", environment.ID}, {"Kind", environmentKind(environment)}}
	if environment.IsPreview() {
		fields = append(fields, [2]string{"Pull request", "#" + strconv.Itoa(*environment.PR)})
	}
	if err := output.Fields(a.out, fields...); err != nil {
		return err
	}
	rows := in.rows()
	if len(rows) == 0 {
		return nil
	}
	fmt.Fprintln(a.out)
	return output.Table(a.out, contentHeaders, rows)
}

func (a *app) environmentsCreate() *cobra.Command {
	var copyFrom string
	var branches []string
	cmd := &cobra.Command{
		Use:   "environment <name>",
		Short: "Create an environment and print its ID",
		Long: `Create an environment, empty or as a copy of another one.

A copy gets the same services with new domains, and the same variables, changed
to point to its own services and databases. Other secrets are copied as they
are. Databases and volumes start empty: no data is copied.`,
		Example: "  tysoncloud create environment staging --copy-from production --branch web=develop",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireName(args[0]); err != nil {
				return err
			}
			if len(branches) > 0 && copyFrom == "" {
				return errors.New("--branch only works with --copy-from")
			}
			ctx := cmd.Context()
			client, project, err := a.inProject(ctx)
			if err != nil {
				return err
			}
			in := api.EnvironmentCreate{Name: args[0]}
			if copyFrom != "" {
				from, err := findEnvironment(ctx, client, project.ID, copyFrom)
				if err != nil {
					return err
				}
				in.CopyFrom = from.ID
				if in.Branches, err = branchesByID(ctx, client, project.ID, from, branches); err != nil {
					return err
				}
			}
			environment, err := client.CreateEnvironment(ctx, project.ID, in)
			if err != nil {
				return err
			}
			a.message("Created environment %q.", environment.Name)
			if environment.Resources > 0 {
				a.message("Copying %s in the background. Check on them with:\n  tysoncloud get environment %s --project %s",
					resources(environment.Resources), environment.Name, project.ID)
			}
			return a.created(environment, environment.ID)
		},
	}
	cmd.Flags().StringVar(&copyFrom, "copy-from", "", "environment to copy (default: start with nothing)")
	_ = cmd.RegisterFlagCompletionFunc("copy-from", a.completeEnvironmentFlag)
	cmd.Flags().StringArrayVar(&branches, "branch", nil, "deploy another branch of a copied GitHub service, as SERVICE=BRANCH (repeatable)")
	return cmd
}

func resources(n int) string {
	if n == 1 {
		return "1 service or database"
	}
	return strconv.Itoa(n) + " services and databases"
}

// branchesByID reads --branch for the GitHub services in an environment.
func branchesByID(ctx context.Context, client *api.Client, project string, from api.Environment, pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	services, err := client.GithubServices(ctx, project, from.ID)
	if err != nil {
		return nil, err
	}
	branches := map[string]string{}
	for _, pair := range pairs {
		name, branch, _ := strings.Cut(pair, "=")
		if branch = strings.TrimSpace(branch); name == "" || branch == "" {
			return nil, fmt.Errorf("--branch needs SERVICE=BRANCH, not %q", pair)
		}
		service, err := resolve("GitHub service", name, services, githubKey)
		if err != nil {
			return nil, fmt.Errorf("--branch: %w in environment %q", err, from.Name)
		}
		branches[service.ID] = branch
	}
	return branches, nil
}

func (a *app) environmentsEdit() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:               "environment <name>",
		Short:             "Rename an environment; its domains stay the same",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeEnvironments,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireName(name); err != nil {
				return err
			}
			client, project, err := a.inProject(cmd.Context())
			if err != nil {
				return err
			}
			environment, err := findEnvironment(cmd.Context(), client, project.ID, args[0])
			if err != nil {
				return err
			}
			if err := client.RenameEnvironment(cmd.Context(), project.ID, environment.ID, name); err != nil {
				return err
			}
			a.message("Renamed environment %q to %q.", environment.Name, name)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	_ = cmd.MarkFlagRequired("name")
	return cmd
}

func (a *app) environmentsDelete() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "environment <name>",
		Short: "Delete an environment and everything in it",
		Long: `Delete an environment with its services, databases, volumes and their data.

Production can only be deleted with its project. A preview comes back with the
next push to its pull request; closing the pull request deletes it for good.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeEnvironments,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, project, err := a.inProject(cmd.Context())
			if err != nil {
				return err
			}
			environment, err := findEnvironment(cmd.Context(), client, project.ID, args[0])
			if err != nil {
				return err
			}
			if environment.IsProduction() {
				return errors.New("production can only be deleted together with its project")
			}
			question := fmt.Sprintf("Delete environment %q (%s) of project %q with its %s, and all their data?",
				environment.Name, environment.ID, project.Name, resources(environment.Resources))
			if project.PreviewBaseID == environment.ID {
				question = "Pull request previews copy this environment, and will copy production instead. " + question
			}
			if err := a.confirm(yes, question); err != nil {
				return err
			}
			if err := client.DeleteEnvironment(cmd.Context(), project.ID, environment.ID); err != nil {
				return err
			}
			a.message("Deleted environment %q.", environment.Name)
			return nil
		},
	}
	yesFlag(cmd, &yes)
	return cmd
}

func (a *app) environmentsPromote() *cobra.Command {
	var only []string
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "environment <name>",
		Short: "Deploy what's in an environment to production",
		Long: `Compare an environment with production, and deploy the differences there.

Things are matched by type and name. You see the plan before anything happens,
and nothing is deleted from production. What production already has keeps its own
variables, domains and data: only the image or commit and the port change. New
services get a new domain and a copy of the variables, changed to point to
production. New databases start empty.

Pull request previews can't be promoted; merge the pull request instead.

With --dry-run --json, prints the plan as JSON.`,
		Example:           "  tysoncloud promote environment staging --dry-run\n  tysoncloud promote environment staging --only web",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeEnvironments,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, project, err := a.inProject(ctx)
			if err != nil {
				return err
			}
			environment, err := findEnvironment(ctx, client, project.ID, args[0])
			if err != nil {
				return err
			}
			promotion, err := client.Promotion(ctx, project.ID, environment.ID)
			if err != nil {
				return err
			}
			chosen, err := choosePromotion(promotion.Items, only)
			if err != nil {
				return err
			}

			if dryRun && a.json {
				return output.JSON(a.out, promotion)
			}
			a.message("Plan to promote %q to production in project %q:", environment.Name, project.Name)
			a.printPromotion(promotion.Items, chosen)
			switch {
			case dryRun:
				a.message("Dry run: nothing was changed.")
				return nil
			case len(chosen) == 0:
				a.message("Nothing to promote.")
				if a.json {
					return output.JSON(a.out, api.PromotionStarted{Items: []string{}})
				}
				return nil
			}
			if err := a.confirm(yes, "Deploy these changes to production?"); err != nil {
				return err
			}
			started, err := client.Promote(ctx, project.ID, environment.ID, promotion.Fingerprint, chosen)
			if err != nil {
				return err
			}
			for _, key := range chosen {
				if !slices.Contains(started.Items, key) {
					a.message("Warning: %s couldn't be promoted.", key)
				}
			}
			a.message("Deploying to production in the background. Check on it with:\n  tysoncloud get environment production --project %s", project.ID)
			if a.json {
				return output.JSON(a.out, started)
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&only, "only", nil, "promote just this service or database, by name or as TYPE:NAME (repeatable)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the plan and change nothing")
	yesFlag(cmd, &yes)
	return cmd
}

// choosePromotion returns the keys to promote: everything that can be, or what
// only names. The API checks this too, but after the user has confirmed.
func choosePromotion(items []api.PromotionItem, only []string) ([]string, error) {
	var chosen []string
	if len(only) == 0 {
		for _, item := range items {
			if item.Promotable() {
				chosen = append(chosen, item.Key)
			}
		}
	}
	for _, ref := range only {
		item, err := resolve("service or database", ref, items, promotionKey)
		if err != nil {
			return nil, err
		}
		switch {
		case item.Action == api.PromoteBlocked:
			return nil, fmt.Errorf("%s can't be promoted: %s", promotionName(item), item.Reason)
		case !item.Promotable():
			return nil, fmt.Errorf("%s has nothing to promote", promotionName(item))
		case !slices.Contains(chosen, item.Key):
			chosen = append(chosen, item.Key)
		}
	}
	for _, item := range items {
		if !slices.Contains(chosen, item.Key) {
			continue
		}
		for _, required := range item.Requires {
			if !slices.Contains(chosen, required) {
				return nil, fmt.Errorf("%s uses %s, which isn't in production yet; add --only %s", promotionName(item), required, required)
			}
		}
	}
	return chosen, nil
}

func promotionKey(i api.PromotionItem) (string, string) { return i.Key, i.Name }

func promotionName(i api.PromotionItem) string {
	kind := i.Type
	if kind == "github_service" {
		kind = "GitHub service"
	}
	return fmt.Sprintf("%s %q", kind, i.Name)
}

func (a *app) printPromotion(items []api.PromotionItem, chosen []string) {
	verbs := map[string]string{
		api.PromoteCreate: "create", api.PromoteUpdate: "change", api.PromoteUnchanged: "unchanged",
		api.PromoteBlocked: "blocked", api.PromoteOnlyInProduction: "kept",
	}
	overwritten := false
	for _, item := range items {
		verb := verbs[item.Action]
		if verb == "" {
			verb = item.Action
		}
		if item.Promotable() && !slices.Contains(chosen, item.Key) {
			verb = "skipped"
		}
		what := promotionName(item)
		if item.Action == api.PromoteOnlyInProduction {
			what += " (only in production)"
		}
		a.message("  %-9s  %s", verb, what)
		detail := func(format string, args ...any) {
			a.message("               %s", output.Clean(fmt.Sprintf(format, args...)))
		}
		if verb == "skipped" {
			continue
		}
		for _, c := range item.Changes {
			if item.Action == api.PromoteCreate {
				detail("%s: %s", c.Field, promotionValue(c.Field, c.To))
			} else {
				detail("%s: %s -> %s", c.Field, promotionValue(c.Field, c.From), promotionValue(c.Field, c.To))
			}
		}
		if item.Reason != "" {
			detail("%s", item.Reason)
		}
		if !item.Promotable() {
			continue
		}
		overwritten = overwritten || item.Type == "github_service"
		if item.Action == api.PromoteCreate && item.Type == "database" {
			detail("starts empty; no data is copied")
		}
		if item.Status == "failed" {
			detail("warning: it's failing in this environment")
		}
		if len(item.MissingEnv) > 0 {
			detail("warning: production doesn't have %s; add what this version needs there first, since variables aren't copied", strings.Join(item.MissingEnv, ", "))
		}
	}
	if overwritten {
		a.message("The next push to a GitHub service's production branch deploys over the promoted commit, so merge it there too.")
	}
}

func promotionValue(field, value string) string {
	switch {
	case value == "":
		return "unknown"
	case field == "commit" && len(value) > 7:
		return value[:7]
	}
	return value
}
