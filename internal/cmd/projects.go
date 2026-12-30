package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

func (a *app) projectsCmd() *cobra.Command {
	c := group("projects", "Manage projects",
		a.projectsList(), a.projectsGet(), a.projectsCreate(), a.projectsEdit(), a.projectsDelete(), a.projectsUse())
	c.Aliases = []string{"project"}
	return c
}

func (a *app) projectsList() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List your projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			projects, err := client.Projects(cmd.Context())
			if err != nil {
				return err
			}
			return table(a, projects, []string{"NAME", "ID"}, func(p api.Project) []string {
				return []string{p.Name, p.ID}
			})
		},
	}
}

func (a *app) projectsGet() *cobra.Command {
	return &cobra.Command{
		Use:               "get [project]",
		Short:             "Show a project (the selected one by default)",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: a.completeProjects,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				a.project = args[0]
			}
			client, project, err := a.inProject(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				return output.JSON(a.out, project)
			}
			fields := [][2]string{{"Name", project.Name}, {"ID", project.ID}}
			if project.PreviewBaseID != "" {
				base, err := findEnvironment(cmd.Context(), client, project.ID, project.PreviewBaseID)
				if err != nil {
					return err
				}
				fields = append(fields, [2]string{"Previews copy", base.Name})
			}
			return output.Fields(a.out, fields...)
		},
	}
}

func (a *app) projectsCreate() *cobra.Command {
	return &cobra.Command{
		Use:   "create <name>",
		Short: "Create a project and print its ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireName(args[0]); err != nil {
				return err
			}
			client, err := a.client()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			return create(a, "project", args[0],
				func() ([]api.Project, error) { return client.Projects(ctx) }, projectKey,
				func() error { return client.CreateProject(ctx, args[0]) }, nil)
		},
	}
}

func (a *app) projectsEdit() *cobra.Command {
	var name, previewsFrom string
	cmd := &cobra.Command{
		Use:   "edit <project>",
		Short: "Rename a project, or choose which environment its previews copy",
		Long: `Rename a project, or choose which environment its pull request previews copy.

Each open pull request gets its own copy of that environment, with empty
databases. Secrets are copied too, so choose one whose keys are safe to use in
previews. It's production unless you change it.`,
		Example:           "  tysoncloud projects edit demo --name shop\n  tysoncloud projects edit demo --previews-from staging",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeProjects,
		RunE: func(cmd *cobra.Command, args []string) error {
			var update api.ProjectUpdate
			if cmd.Flags().Changed("name") {
				if err := requireName(name); err != nil {
					return err
				}
				update.Name = &name
			}
			client, err := a.client()
			if err != nil {
				return err
			}
			project, err := findProject(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			var base api.Environment
			if cmd.Flags().Changed("previews-from") {
				if base, err = findEnvironment(cmd.Context(), client, project.ID, previewsFrom); err != nil {
					return err
				}
				update.PreviewBaseID = &base.ID
			}
			if err := client.UpdateProject(cmd.Context(), project.ID, update); err != nil {
				return err
			}
			if update.PreviewBaseID != nil {
				a.message("Pull request previews of project %q now copy environment %q.", project.Name, base.Name)
			}
			if update.Name == nil {
				return nil
			}
			a.message("Renamed project %q to %q.", project.Name, name)
			return updateDefaultProject(project.ID, &config.ProjectRef{ID: project.ID, Name: name})
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&previewsFrom, "previews-from", "", "environment that pull request previews copy")
	_ = cmd.RegisterFlagCompletionFunc("previews-from", func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			a.project = args[0] // the one being edited, not the selected one
		}
		return a.completeEnvironmentFlag(cmd, args, toComplete)
	})
	cmd.MarkFlagsOneRequired("name", "previews-from")
	return cmd
}

func (a *app) projectsDelete() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:               "delete <project>",
		Short:             "Delete a project and everything in it",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeProjects,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			project, err := findProject(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			if err := a.confirm(yes, fmt.Sprintf("Delete project %q (%s) with all its services, databases and data?", project.Name, project.ID)); err != nil {
				return err
			}
			if err := client.DeleteProject(cmd.Context(), project.ID); err != nil {
				return err
			}
			a.message("Deleted project %q.", project.Name)
			return updateDefaultProject(project.ID, nil)
		},
	}
	yesFlag(cmd, &yes)
	return cmd
}

func (a *app) projectsUse() *cobra.Command {
	return &cobra.Command{
		Use:               "use <project>",
		Short:             "Set the default project",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeProjects,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			project, err := findProject(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			settings, err := config.LoadSettings()
			if err != nil {
				return err
			}
			settings.DefaultProject = &config.ProjectRef{ID: project.ID, Name: project.Name}
			if err := config.SaveSettings(settings); err != nil {
				return err
			}
			a.message("Now using project %q.", project.Name)
			return nil
		},
	}
}

// updateDefaultProject replaces the default project if it is the given one.
func updateDefaultProject(id string, ref *config.ProjectRef) error {
	settings, err := config.LoadSettings()
	if err != nil || settings.DefaultProject == nil || settings.DefaultProject.ID != id {
		return err
	}
	settings.DefaultProject = ref
	return config.SaveSettings(settings)
}
