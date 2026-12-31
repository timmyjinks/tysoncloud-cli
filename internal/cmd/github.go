package cmd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

var errNoGithub = errors.New("GitHub isn't connected; connect it in the dashboard at " + config.DashboardURL)

func (a *app) githubStatus() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether GitHub is connected",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			connections, err := client.GithubConnections(cmd.Context())
			if err != nil {
				return err
			}
			ghApp, err := client.GithubApp(cmd.Context())
			if err != nil {
				return err
			}

			status := struct {
				Connected      bool   `json:"connected"`
				InstallationID int64  `json:"installation_id,omitempty"`
				ManageURL      string `json:"manage_url,omitempty"`
				InstallURL     string `json:"install_url,omitempty"`
				DashboardURL   string `json:"dashboard_url"`
			}{InstallURL: ghApp.InstallURL, DashboardURL: config.DashboardURL}
			if len(connections) > 0 {
				status.Connected = true
				status.InstallationID = connections[0].InstallationID
				status.ManageURL = fmt.Sprintf("https://github.com/settings/installations/%d", status.InstallationID)
			}

			if a.json {
				return output.JSON(a.out, status)
			}
			if status.Connected {
				return output.Fields(a.out,
					[2]string{"GitHub", "connected"},
					[2]string{"Installation", strconv.FormatInt(status.InstallationID, 10)},
					[2]string{"Change repository access", status.ManageURL})
			}
			return output.Fields(a.out,
				[2]string{"GitHub", "not connected"},
				[2]string{"Connect in the dashboard", status.DashboardURL},
				[2]string{"Install link", status.InstallURL})
		},
	}
}

func githubRepos(ctx context.Context, client *api.Client) (api.GithubRepos, error) {
	connections, err := client.GithubConnections(ctx)
	if err != nil {
		return api.GithubRepos{}, err
	}
	if len(connections) == 0 {
		return api.GithubRepos{}, errNoGithub
	}
	repos, err := client.GithubRepos(ctx, connections[0].InstallationID)
	if repos.Repositories == nil {
		repos.Repositories = []api.GithubRepo{}
	}
	return repos, err
}

func (a *app) githubRepos() *cobra.Command {
	return &cobra.Command{
		Use:   "repos",
		Short: "List the repositories TYSONCLOUD can deploy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			repos, err := githubRepos(cmd.Context(), client)
			if err != nil {
				return err
			}
			if missing := repos.TotalCount - len(repos.Repositories); missing > 0 {
				a.message("Note: the API only returns the first %d repositories; %d more aren't shown.", len(repos.Repositories), missing)
			}
			return table(a, repos.Repositories, []string{"REPOSITORY", "DEFAULT BRANCH", "PRIVATE", "ID"}, func(r api.GithubRepo) []string {
				return []string{r.FullName, r.DefaultBranch, strconv.FormatBool(r.Private), strconv.FormatInt(r.ID, 10)}
			})
		},
	}
}

func (a *app) findGithubService(ctx context.Context, ref string) (*api.Client, api.GithubService, error) {
	client, project, err := a.inEnvironment(ctx)
	if err != nil {
		return nil, api.GithubService{}, err
	}
	services, err := client.GithubServices(ctx, project.ID, a.env.ID)
	if err != nil {
		return nil, api.GithubService{}, err
	}
	service, err := resolve("GitHub service", ref, services, githubKey)
	service.ProjectID = project.ID
	return client, service, a.notFoundHere(err)
}

func (a *app) getGithubServices() *cobra.Command {
	var scope scopeFlags
	var secrets bool
	cmd := &cobra.Command{
		Use:     "services [name]",
		Aliases: []string{"service"},
		Short:   "List GitHub services, or show one",
		Args:    cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if scope.widened() {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return a.completeGithubServices(cmd, args, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := scope.check(cmd, args); err != nil {
				return err
			}
			if len(args) == 1 {
				return a.showGithubService(cmd.Context(), args[0], secrets)
			}
			if secrets {
				return errors.New("--show-secrets needs a name")
			}
			headers := []string{"NAME", "STATUS", "REPOSITORY", "BRANCH", "PORT", "DOMAIN", "ID"}
			if scope.widened() {
				items, err := a.services(cmd.Context(), scope, api.KindGithub)
				if err != nil {
					return err
				}
				return table(a, scopedGithubServices(items), scope.columns("PROJECT", "ENVIRONMENT", headers), func(s scopedGithubService) []string {
					return scope.columns(s.Project, s.Environment, githubCells(s.GithubService))
				})
			}
			client, project, err := a.inEnvironment(cmd.Context())
			if err != nil {
				return err
			}
			services, err := client.GithubServices(cmd.Context(), project.ID, a.env.ID)
			if err != nil {
				return err
			}
			return table(a, services, headers, githubCells)
		},
	}
	scope.register(cmd, true)
	showSecretsFlag(cmd, &secrets)
	a.environmentFlag(cmd)
	return cmd
}

func githubCells(s api.GithubService) []string {
	return []string{s.Name, s.Status, s.Repo, s.Branch, strconv.Itoa(s.Port), domainCell(s.PublicDomain, s.Public), s.ID}
}

func (a *app) showGithubService(ctx context.Context, ref string, secrets bool) error {
	client, found, err := a.findGithubService(ctx, ref)
	if err != nil {
		return err
	}
	s, err := client.GithubService(ctx, found.ID)
	if err != nil {
		return err
	}
	s.Env = maskEnv(s.Env, secrets)
	if a.json {
		return output.JSON(a.out, s)
	}
	if err := output.Fields(a.out,
		[2]string{"Name", s.Name}, [2]string{"ID", s.ID}, [2]string{"Status", s.Status},
		[2]string{"Repository", s.Repo}, [2]string{"Branch", s.Branch}, [2]string{"Commit", s.CommitSHA}, [2]string{"Root directory", s.RootDir},
		[2]string{"Port", strconv.Itoa(s.Port)},
		[2]string{"Visibility", visibility(s.Public)},
		[2]string{"Public domain", domainField(s.PublicDomain, s.ID, s.Public)}, [2]string{"Private domain", s.PrivateDomain},
	); err != nil {
		return err
	}
	a.printEnv("Environment", s.Env)
	return nil
}

func (a *app) githubCreate() *cobra.Command {
	var (
		repo, branch, rootDir string
		repoID                int64
		port                  int
		domain                domainFlags
		visible               visibilityFlags
		env                   envFlags
	)
	cmd := &cobra.Command{
		Use:     "service <name>",
		Aliases: []string{"services"},
		Short:   "Build and deploy a repository, and print the new service's ID",
		Example: "  tysoncloud create github service web --repo me/site --port 3000",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := errors.Join(requireName(args[0]), requirePort(port)); err != nil {
				return err
			}
			wanted := visible.wanted(cmd)
			label, err := domain.label(cmd, "")
			if err != nil {
				return err
			}
			vars, err := env.apply(nil)
			if err != nil {
				return err
			}
			envText, err := a.formatEnv(vars)
			if err != nil {
				return err
			}

			ctx := cmd.Context()
			client, project, err := a.inEnvironment(ctx)
			if err != nil {
				return err
			}
			if repoID == 0 {
				found, err := findRepo(ctx, client, repo)
				if err != nil {
					return err
				}
				repo, repoID = found.FullName, found.ID
				if branch == "" {
					branch = found.DefaultBranch
				}
			}
			if branch == "" {
				branch = "main"
			}

			if isPrivate(wanted) {
				if err := requirePrivateServices(ctx, client); err != nil {
					return err
				}
			}
			service, err := client.CreateGithubService(ctx, project.ID, api.GithubServiceCreate{
				Name: args[0], Repo: repo, RepoID: repoID, Port: port,
				Domain: domainPayload(label), RootDir: rootDir, Branch: branch, Env: envText, Public: wanted,
				EnvironmentID: a.env.ID,
			})
			if err != nil {
				return err
			}
			if isPrivate(wanted) {
				if err := confirmPrivate(service.Name, service.Public); err != nil {
					return err
				}
			}
			a.message("Created GitHub service %q from %s (%s).", args[0], repo, branch)
			a.buildStarted(project.ID, service.ID)
			return a.created(service, service.ID)
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "repository, as owner/name")
	cmd.Flags().Int64Var(&repoID, "repo-id", 0, "GitHub's repository ID; only needed if 'get github repos' doesn't show it")
	cmd.Flags().StringVar(&branch, "branch", "", "branch to deploy (default: the repository's default branch)")
	cmd.Flags().StringVar(&rootDir, "root-dir", ".", "directory to build, relative to the repository")
	completeFiles(cmd, "root-dir")
	cmd.Flags().IntVar(&port, "port", 0, "port the app listens on")
	_ = cmd.MarkFlagRequired("repo")
	_ = cmd.MarkFlagRequired("port")
	domain.register(cmd, false)
	visible.register(cmd, false)
	env.register(cmd, false)
	a.environmentFlag(cmd)
	return cmd
}

func findRepo(ctx context.Context, client *api.Client, name string) (api.GithubRepo, error) {
	repos, err := githubRepos(ctx, client)
	if err != nil {
		return api.GithubRepo{}, err
	}
	for _, r := range repos.Repositories {
		if strings.EqualFold(r.FullName, name) {
			return r, nil
		}
	}
	if repos.TotalCount > len(repos.Repositories) {
		return api.GithubRepo{}, fmt.Errorf("repository %q isn't among the first %d the API returns; pass its ID with --repo-id", name, len(repos.Repositories))
	}
	return api.GithubRepo{}, fmt.Errorf("TYSONCLOUD can't access repository %q; see `tysoncloud get github repos`, and `tysoncloud get github status` for where to grant access", name)
}

// buildStarted explains that the work carries on in the background.
func (a *app) buildStarted(projectID, serviceID string) {
	command := fmt.Sprintf("tysoncloud logs github service %s --project %s", serviceID, projectID)
	if a.env.ID != "" {
		command += " --environment " + a.env.ID
	}
	a.message("Building in the background. Follow it with:\n  %s", command)
}

// building reports whether a build is waiting or running.
func building(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "pending", "building", "deploying":
		return true
	}
	return false
}

func (a *app) githubEdit() *cobra.Command {
	var (
		name, branch string
		port         int
		domain       domainFlags
		visible      visibilityFlags
		env          envFlags
	)
	cmd := &cobra.Command{
		Use:     "service <name>",
		Aliases: []string{"services"},
		Short:   "Change a GitHub service; anything you don't mention stays the same",
		Long: `Change a GitHub service. Anything you don't mention stays the same.

Changing the branch rebuilds the service. The repository and root directory
can't be changed.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeGithubServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			wanted := visible.wanted(cmd)
			if !changed("name") && !changed("branch") && !changed("port") && !domain.used(cmd) && wanted == nil && !env.used() {
				return errNothingToChange
			}

			ctx := cmd.Context()
			client, found, err := a.findGithubService(ctx, args[0])
			if err != nil {
				return err
			}
			current, err := client.GithubService(ctx, found.ID)
			if err != nil {
				return err
			}
			// The API only stores env once a build is deployed. Until then it
			// reports none, and saving that would lose the real values.
			if building(current.Status) {
				return fmt.Errorf("service %q is still %s; wait for it to finish before editing it", current.Name, current.Status)
			}
			if strings.EqualFold(current.Status, "failed") && len(current.Env) == 0 {
				a.message("Warning: the API has no environment variables for this service. If its first build failed, they were never saved; set them again with --env.")
			}

			if err := checkDomain(cmd, current.Name, current.Public, wanted); err != nil {
				return err
			}

			update := api.GithubServiceUpdate{Name: current.Name, Port: current.Port, Public: wanted}
			if changed("name") {
				if err := requireName(name); err != nil {
					return err
				}
				update.Name = name
			}
			if changed("port") {
				if err := requirePort(port); err != nil {
					return err
				}
				update.Port = port
			}
			if changed("branch") {
				branch = strings.TrimSpace(branch)
				if branch == "" {
					return errors.New("--branch can't be empty")
				}
				if branch != current.Branch {
					update.Branch = &branch
				}
			}

			if update.Domain, err = githubDomain(cmd, domain, current); err != nil {
				return err
			}

			vars, err := env.apply(current.Env)
			if err != nil {
				return err
			}
			if update.Branch != nil && len(vars) == 0 && len(current.Env) > 0 {
				return errors.New("the API keeps the old variables when a rebuild starts with none; remove them and change the branch in two separate edits")
			}
			if update.Env, err = a.formatEnv(vars); err != nil {
				return err
			}

			if isPrivate(wanted) {
				if err := requirePrivateServices(ctx, client); err != nil {
					return err
				}
			}
			saved, err := client.UpdateGithubService(ctx, found.ProjectID, found.ID, update)
			if err != nil {
				return err
			}
			if isPrivate(wanted) {
				if err := confirmPrivate(saved.Name, saved.Public); err != nil {
					return err
				}
			}
			a.message("Updated GitHub service %q.", update.Name)
			if update.Branch != nil {
				a.buildStarted(found.ProjectID, found.ID)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&branch, "branch", "", "branch to deploy; changing it rebuilds")
	cmd.Flags().IntVar(&port, "port", 0, "port the app listens on")
	domain.register(cmd, true)
	visible.register(cmd, true)
	env.register(cmd, true)
	a.environmentFlag(cmd)
	return cmd
}

// githubDomain differs from plain services, where null means "generated": here
// the API takes null as "keep". The generated domain is therefore asked for by
// its own label, the service ID.
func githubDomain(cmd *cobra.Command, flags domainFlags, current api.GithubService) (*string, error) {
	if !flags.used(cmd) && !strings.HasPrefix(current.PublicDomain, domainPrefix) {
		return nil, nil // not a domain the API can be asked for by label
	}
	label, err := flags.label(cmd, customLabel(current.PublicDomain, current.ID))
	if err != nil {
		return nil, err
	}
	if label == "" {
		label = current.ID
	}
	return domainPayload(label), nil
}

func (a *app) githubRedeploy() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "service <name>",
		Aliases:           []string{"services"},
		Short:             "Rebuild a GitHub service from its branch",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeGithubServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, service, err := a.findGithubService(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if _, err := client.RedeployGithubService(cmd.Context(), service.ProjectID, service.ID); err != nil {
				return err
			}
			a.message("Redeploying GitHub service %q.", service.Name)
			a.buildStarted(service.ProjectID, service.ID)
			return nil
		},
	}
	a.environmentFlag(cmd)
	return cmd
}

func (a *app) githubDelete() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:               "service <name>",
		Aliases:           []string{"services"},
		Short:             "Delete a GitHub service (the repository isn't touched)",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeGithubServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, service, err := a.findGithubService(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := a.confirm(yes, fmt.Sprintf("Delete GitHub service %q (%s)%s?", service.Name, service.ID, a.where())); err != nil {
				return err
			}
			if err := client.DeleteGithubService(cmd.Context(), service.ProjectID, service.ID); err != nil {
				return err
			}
			a.message("Deleted GitHub service %q.", service.Name)
			return nil
		},
	}
	yesFlag(cmd, &yes)
	a.environmentFlag(cmd)
	return cmd
}

func (a *app) githubLogs() *cobra.Command {
	var previous bool
	cmd := &cobra.Command{
		Use:     "service <name>",
		Aliases: []string{"services"},
		Short:   "Follow a GitHub service's build or runtime logs",
		Long: logsHelp + `

Shows the build while one is running, otherwise the running app. When a build
finishes, run the command again to follow the app.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeGithubServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, service, err := a.findGithubService(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if previous {
				if err := requirePreviousLogs(cmd.Context(), client); err != nil {
					return err
				}
				return client.GithubServiceLogs(cmd.Context(), service.ProjectID, service.ID, true, a.printLog)
			}
			return a.logsEnded(cmd.Context(), client.GithubServiceLogs(cmd.Context(), service.ProjectID, service.ID, false, a.printLog))
		},
	}
	previousFlag(cmd, &previous)
	a.environmentFlag(cmd)
	return cmd
}
