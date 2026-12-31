package cmd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

// unsetStorageGB is what the API provisions when a database has no size.
const unsetStorageGB = 5

const usageTimeout = 5 * time.Second

func (a *app) findDatabase(ctx context.Context, ref string) (*api.Client, api.Database, error) {
	client, project, err := a.inEnvironment(ctx)
	if err != nil {
		return nil, api.Database{}, err
	}
	databases, err := client.Databases(ctx, project.ID, a.env.ID)
	if err != nil {
		return nil, api.Database{}, err
	}
	database, err := resolve("database", ref, databases, databaseKey)
	database.ProjectID = project.ID
	return client, database, a.notFoundHere(err)
}

func (a *app) getDatabases() *cobra.Command {
	var scope scopeFlags
	var secrets bool
	cmd := &cobra.Command{
		Use:     "databases [name]",
		Aliases: []string{"database", "db"},
		Short:   "List databases, or show one with its size and connection details",
		Args:    cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if scope.widened() {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return a.completeDatabases(cmd, args, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := scope.check(cmd, args); err != nil {
				return err
			}
			if len(args) == 1 {
				return a.showDatabase(cmd.Context(), args[0], secrets)
			}
			if secrets {
				return errors.New("--show-secrets needs a name")
			}
			headers := []string{"NAME", "STATUS", "ENGINE", "STORAGE", "ID"}
			if scope.widened() {
				items, err := a.services(cmd.Context(), scope, api.KindDatabase)
				if err != nil {
					return err
				}
				return table(a, scopedDatabases(items), scope.columns("PROJECT", "ENVIRONMENT", headers), func(d scopedDatabase) []string {
					return scope.columns(d.Project, d.Environment, databaseCells(d.Database))
				})
			}
			client, project, err := a.inEnvironment(cmd.Context())
			if err != nil {
				return err
			}
			databases, err := client.Databases(cmd.Context(), project.ID, a.env.ID)
			if err != nil {
				return err
			}
			return table(a, databases, headers, databaseCells)
		},
	}
	scope.register(cmd, true)
	showSecretsFlag(cmd, &secrets)
	a.environmentFlag(cmd)
	return cmd
}

func databaseCells(d api.Database) []string {
	return []string{d.Name, d.Status, d.Engine, gigabytes(d.StorageGB), d.ID}
}

func gigabytes(n int) string { return strconv.Itoa(n) + " GB" }

func (a *app) showDatabase(ctx context.Context, ref string, secrets bool) error {
	client, found, err := a.findDatabase(ctx, ref)
	if err != nil {
		return err
	}
	d, err := client.Database(ctx, found.ID)
	if err != nil {
		return err
	}
	d.Env = maskEnv(d.Env, secrets)
	usage := databaseUsage(ctx, client, d.ID)
	d.Usage = &usage
	if a.json {
		return output.JSON(a.out, d)
	}
	fields := [][2]string{{"Name", d.Name}, {"ID", d.ID}}
	if d.Status != "" {
		fields = append(fields, [2]string{"Status", d.Status})
	}
	if d.StatusReason != "" {
		fields = append(fields, [2]string{"Status detail", d.StatusReason})
	}
	fields = append(fields,
		[2]string{"Engine", d.Engine}, [2]string{"Storage", gigabytes(d.StorageGB)},
		[2]string{"Data size", usedSize(usage, usage.DataBytes)},
		[2]string{"WAL size", usedSize(usage, usage.WALBytes)},
		[2]string{"Private domain", d.InternalDomain}, [2]string{"Port", strconv.Itoa(d.Port)},
	)
	if err := output.Fields(a.out, fields...); err != nil {
		return err
	}
	a.printEnv("Credentials", d.Env)
	return nil
}

// databaseUsage never fails: sizes are extra, and an older API or a database
// that doesn't answer shouldn't hide the connection details.
func databaseUsage(ctx context.Context, client *api.Client, id string) api.DatabaseUsage {
	ctx, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()
	usage, err := client.DatabaseUsage(ctx, id)
	if err != nil {
		return api.DatabaseUsage{}
	}
	return usage
}

// usedSize formats in binary units, which is how storage is provisioned.
func usedSize(usage api.DatabaseUsage, bytes *int64) string {
	if !usage.Available || bytes == nil {
		return "unavailable"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value, unit := float64(*bytes), 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d B", *bytes)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

func (a *app) databasesCreate() *cobra.Command {
	var engine string
	var storage int
	cmd := &cobra.Command{
		Use:     "database <name>",
		Aliases: []string{"databases", "db"},
		Short:   "Create a database and print its ID",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireName(args[0]); err != nil {
				return err
			}
			if storage < 1 {
				return errors.New("--storage must be 1 or more")
			}
			ctx := cmd.Context()
			client, project, err := a.inEnvironment(ctx)
			if err != nil {
				return err
			}
			return create(a, "database", args[0],
				func() ([]api.Database, error) { return client.Databases(ctx, project.ID, a.env.ID) }, databaseKey,
				func() error {
					return client.CreateDatabase(ctx, project.ID, api.DatabaseSpec{Name: args[0], Engine: engine, StorageGB: storage, EnvironmentID: a.env.ID})
				}, nil)
		},
	}
	cmd.Flags().StringVar(&engine, "engine", "postgres", "database engine")
	cmd.Flags().IntVar(&storage, "storage", 0, "storage in GB")
	_ = cmd.MarkFlagRequired("storage")
	a.environmentFlag(cmd)
	return cmd
}

func (a *app) databasesEdit() *cobra.Command {
	var name string
	var storage int
	cmd := &cobra.Command{
		Use:               "database <name>",
		Aliases:           []string{"databases", "db"},
		Short:             "Rename a database or give it more storage",
		Long:              "Rename a database or give it more storage. The engine can't be changed, and storage can't shrink.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeDatabases,
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			if !changed("name") && !changed("storage") {
				return errNothingToChange
			}
			client, found, err := a.findDatabase(cmd.Context(), args[0])
			if err != nil {
				return err
			}

			// The API needs all three fields every time.
			spec := api.DatabaseSpec{Name: found.Name, Engine: found.Engine, StorageGB: found.StorageGB}
			if changed("name") {
				if err := requireName(name); err != nil {
					return err
				}
				spec.Name = name
			}
			if changed("storage") {
				size := found.StorageGB
				if size <= 0 {
					size = unsetStorageGB
				}
				if storage < size {
					return fmt.Errorf("storage can't shrink; this database has %s", gigabytes(size))
				}
				spec.StorageGB = storage
			}
			if err := client.UpdateDatabase(cmd.Context(), found.ProjectID, found.ID, spec); err != nil {
				return err
			}
			a.message("Updated database %q.", spec.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().IntVar(&storage, "storage", 0, "storage in GB")
	a.environmentFlag(cmd)
	return cmd
}

func (a *app) databasesDelete() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:               "database <name>",
		Aliases:           []string{"databases", "db"},
		Short:             "Delete a database and its data",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeDatabases,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, database, err := a.findDatabase(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := a.confirm(yes, fmt.Sprintf("Delete database %q (%s)%s and all its data?", database.Name, database.ID, a.where())); err != nil {
				return err
			}
			if err := client.DeleteDatabase(cmd.Context(), database.ProjectID, database.ID); err != nil {
				return err
			}
			a.message("Deleted database %q.", database.Name)
			return nil
		},
	}
	yesFlag(cmd, &yes)
	a.environmentFlag(cmd)
	return cmd
}

func (a *app) databasesLogs() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "database <name>",
		Aliases: []string{"databases", "db"},
		Short:   "Follow a database's logs",
		Long: logsHelp + `

While the database isn't running, this shows why, and switches to its logs once
it starts.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeDatabases,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, database, err := a.findDatabase(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return a.logsEnded(cmd.Context(), client.DatabaseLogs(cmd.Context(), database.ProjectID, database.ID, a.printLog))
		},
	}
	a.environmentFlag(cmd)
	return cmd
}
