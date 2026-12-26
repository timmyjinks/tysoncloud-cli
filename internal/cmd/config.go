package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

func (a *app) configCmd() *cobra.Command {
	return group("config", "Create services and databases from a "+config.DefaultFile+" file",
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

// readConfig loads and validates a config file, printing any problems.
func (a *app) readConfig(file string) (string, config.Project, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", config.Project{}, err
	}
	content := string(data)
	parsed, issues := config.ParseProject(content)
	if len(issues) > 0 {
		a.message("%s:", file)
		for _, issue := range issues {
			a.issue(issue.Line, issue.Message)
		}
		return "", parsed, fmt.Errorf("%s has %d problem(s)", file, len(issues))
	}
	return content, parsed, nil
}

func (a *app) configValidate() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check a config file without contacting the API",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if _, _, err := a.readConfig(file); err != nil {
				return err
			}
			a.message("%s is valid.", file)
			return nil
		},
	}
	fileFlag(cmd, &file)
	return cmd
}

func nameTaken[T any](name string, items []T, k key[T]) bool {
	return slices.ContainsFunc(items, func(item T) bool {
		_, existing := k(item)
		return existing == name
	})
}

func (a *app) configApply() *cobra.Command {
	var file string
	var yes bool
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Create everything in a config file (never updates or deletes)",
		Long: `Create the services, volumes and databases in a config file.

This only creates. It never updates or deletes anything, and it stops without
making changes if any name in the file already exists in the project.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			content, parsed, err := a.readConfig(file)
			if err != nil {
				return err
			}

			ctx := cmd.Context()
			client, project, err := a.inProject(ctx)
			if err != nil {
				return err
			}
			services, err := client.Services(ctx, project.ID)
			if err != nil {
				return err
			}
			databases, err := client.Databases(ctx, project.ID)
			if err != nil {
				return err
			}

			var taken []string
			for _, s := range parsed.Services {
				if nameTaken(s.Name, services, serviceKey) {
					taken = append(taken, fmt.Sprintf("service %q", s.Name))
				}
			}
			for _, d := range parsed.Databases {
				if nameTaken(d.Name, databases, databaseKey) {
					taken = append(taken, fmt.Sprintf("database %q", d.Name))
				}
			}
			var private []string
			for _, s := range parsed.Services {
				if isPrivate(s.Public) {
					private = append(private, s.Name)
				}
			}
			if len(private) > 0 {
				if err := requirePrivateServices(ctx, client); err != nil {
					return err
				}
			}
			if len(taken) > 0 {
				return fmt.Errorf("already in project %q: %s. Config apply only creates, so nothing was changed", project.Name, strings.Join(taken, ", "))
			}

			a.message("This will create in project %q:", project.Name)
			for _, s := range parsed.Services {
				line := fmt.Sprintf("  service %q from %s on port %d", s.Name, s.Image, s.Port)
				if isPrivate(s.Public) {
					line += ", private"
				}
				if s.Volume != nil {
					line += fmt.Sprintf(", with a %s volume at %s", gigabytes(s.Volume.StorageGB), s.Volume.MountPath)
				}
				a.message("%s", line)
			}
			for _, d := range parsed.Databases {
				size := d.StorageGB
				if size == 0 {
					size = unsetStorageGB
				}
				a.message("  database %q (%s, %s)", d.Name, d.Engine, gigabytes(size))
			}
			if err := a.confirm(yes, "Create these?"); err != nil {
				return err
			}

			if err := client.ApplyConfig(ctx, project.ID, content); err != nil {
				return err
			}
			if len(private) > 0 {
				created, err := client.Services(ctx, project.ID)
				if err != nil {
					return fmt.Errorf("created everything, but couldn't check that the private services are private: %w", err)
				}
				var problems []error
				for _, s := range created {
					if slices.Contains(private, s.Name) {
						problems = append(problems, confirmPrivate(s.Name, s.Public))
					}
				}
				if err := errors.Join(problems...); err != nil {
					return err
				}
			}
			a.message("Created %d service(s) and %d database(s).", len(parsed.Services), len(parsed.Databases))
			return nil
		},
	}
	fileFlag(cmd, &file)
	yesFlag(cmd, &yes)
	return cmd
}
