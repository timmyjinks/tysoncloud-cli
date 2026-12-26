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
			_, project, err := a.inProject(cmd.Context())
			if err != nil {
				return err
			}
			if a.json {
				return output.JSON(a.out, project)
			}
			return output.Fields(a.out, [2]string{"Name", project.Name}, [2]string{"ID", project.ID})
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
	var name string
	cmd := &cobra.Command{
		Use:               "edit <project>",
		Short:             "Rename a project",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeProjects,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireName(name); err != nil {
				return err
			}
			client, err := a.client()
			if err != nil {
				return err
			}
			project, err := findProject(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			if err := client.RenameProject(cmd.Context(), project.ID, name); err != nil {
				return err
			}
			a.message("Renamed project %q to %q.", project.Name, name)

			return updateDefaultProject(project.ID, &config.ProjectRef{ID: project.ID, Name: name})
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	_ = cmd.MarkFlagRequired("name")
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
