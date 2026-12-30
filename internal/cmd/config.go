package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

func (a *app) configCmd() *cobra.Command {
	return group("config", "Create and update services and databases from a "+config.DefaultFile+" file",
		a.configInit(), a.configValidate(), a.configApply())
}

func fileFlag(cmd *cobra.Command, file *string) {
	cmd.Flags().StringVarP(file, "file", "f", config.DefaultFile, "config file")
	completeFiles(cmd, "file")
}

func (a *app) configInit() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write an example config file",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("%s already exists", file)
			}
			if err != nil {
				return err
			}
			_, err = f.WriteString(config.Example)
			if err := errors.Join(err, f.Close()); err != nil {
				return err
			}
			a.message("Wrote %s. Edit it, then run `tysoncloud config apply`.", file)
			return nil
		},
	}
	fileFlag(cmd, &file)
	return cmd
}

// readConfig loads and validates a config file.
func readConfig(file string) (config.Project, []config.Issue, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return config.Project{}, nil, err
	}
	parsed, issues := config.ParseProject(string(data))
	return parsed, issues, nil
}

func (a *app) printIssues(file string, issues []config.Issue) error {
	if len(issues) == 0 {
		return nil
	}
	a.message("%s:", file)
	for _, issue := range issues {
		a.issue(issue.Line, issue.Message)
	}
	return invalidConfig(file, issues)
}

func invalidConfig(file string, issues []config.Issue) error {
	return fmt.Errorf("%s has %d problem(s)", file, len(issues))
}

func (a *app) configValidate() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check a config file without contacting the API",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			_, issues, err := readConfig(file)
			if err != nil {
				return err
			}
			if a.json {
				if issues == nil {
					issues = []config.Issue{}
				}
				if err := output.JSON(a.out, struct {
					File   string         `json:"file"`
					Valid  bool           `json:"valid"`
					Issues []config.Issue `json:"issues"`
				}{file, len(issues) == 0, issues}); err != nil {
					return err
				}
				if len(issues) > 0 {
					return invalidConfig(file, issues)
				}
				return nil
			}
			if err := a.printIssues(file, issues); err != nil {
				return err
			}
			a.message("%s is valid.", file)
			return nil
		},
	}
	fileFlag(cmd, &file)
	return cmd
}

func (a *app) configApply() *cobra.Command {
	var file string
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Create and update what's in a config file (never deletes)",
		Long: `Make the project match the services, volumes and databases in a config file.

Things are matched by name. What's missing is created and what differs is
changed; you see the plan before anything happens. Nothing is ever deleted:
services, databases, volumes and variables that aren't in the file are kept, and
so is any setting the file leaves out. Changing a service restarts it.

An env value can take secrets and addresses from elsewhere:

  ${NAME}                             a variable from your shell
  ${file:path}                        a file, relative to the config file
  ${database.<name>.<field>}          private_domain, port, host, dbname,
                                      username, password, uri or jdbc-uri
  ${service.<name>.private_domain}    where a service answers inside the project

Write $${ for a literal ${.`,
		Example: "  tysoncloud config apply --dry-run\n  tysoncloud config apply --yes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			parsed, issues, err := readConfig(file)
			if err != nil {
				return err
			}
			if err := a.printIssues(file, issues); err != nil {
				return err
			}

			ctx := cmd.Context()
			client, project, err := a.inEnvironment(ctx)
			if err != nil {
				return err
			}
			if a.env.IsPreview() {
				return fmt.Errorf("%s is a pull request preview, which follows its pull request; config files can't be applied to it", a.env.Name)
			}
			p := &planner{a: a, client: client, project: project, file: parsed, dir: filepath.Dir(file), creds: map[string]map[string]string{}}
			if err := p.build(ctx); err != nil {
				return err
			}
			if p.needPrivate {
				if err := requirePrivateServices(ctx, client); err != nil {
					return err
				}
			}
			if len(p.problems) > 0 {
				a.message("Can't apply %s to project %q%s:", file, project.Name, a.where())
				for _, problem := range p.problems {
					a.issue(0, problem)
				}
				return fmt.Errorf("%d problem(s); nothing was changed", len(p.problems))
			}

			p.print()
			switch {
			case dryRun:
				a.message("Dry run: nothing was changed.")
				return nil
			case len(p.steps) == 0:
				a.message("Nothing to change.")
				return nil
			}
			if err := a.confirm(yes, "Apply these changes?"); err != nil {
				return err
			}
			if err := p.run(ctx); err != nil {
				return err
			}
			a.message("Applied %s.", file)
			return nil
		},
	}
	fileFlag(cmd, &file)
	yesFlag(cmd, &yes)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the plan and change nothing")
	a.environmentFlag(cmd)
	return cmd
}
