package cmd

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

var errNothingToChange = errors.New("nothing to change; see --help for what can be edited")

func (a *app) servicesCmd() *cobra.Command {
	c := group("services", "Manage services deployed from Docker images",
		a.servicesList(), a.servicesGet(), a.servicesCreate(), a.servicesEdit(), a.servicesDelete(), a.servicesLogs(), a.servicesProxy(), a.servicesSSH())
	c.Aliases = []string{"service"}
	a.environmentFlag(c)
	return c
}

// findService resolves within the selected project, since the API doesn't check
// that a service belongs to the project in the URL.
func (a *app) findService(ctx context.Context, ref string) (*api.Client, api.Service, error) {
	client, project, err := a.inEnvironment(ctx)
	if err != nil {
		return nil, api.Service{}, err
	}
	services, err := client.Services(ctx, project.ID, a.env.ID)
	if err != nil {
		return nil, api.Service{}, err
	}
	service, err := resolve("service", ref, services, serviceKey)
	service.ProjectID = project.ID
	return client, service, a.notFoundHere(err)
}

func (a *app) servicesList() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List services",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, project, err := a.inEnvironment(cmd.Context())
			if err != nil {
				return err
			}
			services, err := client.Services(cmd.Context(), project.ID, a.env.ID)
			if err != nil {
				return err
			}
			return table(a, services, []string{"NAME", "STATUS", "IMAGE", "PORT", "DOMAIN", "ID"}, func(s api.Service) []string {
				return []string{s.Name, s.Status, s.Image, strconv.Itoa(s.Port), domainCell(s.PublicDomain, s.Public), s.ID}
			})
		},
	}
}

func (a *app) servicesGet() *cobra.Command {
	var show bool
	cmd := &cobra.Command{
		Use:               "get <service>",
		Short:             "Show a service",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, found, err := a.findService(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			s, err := client.Service(cmd.Context(), found.ID)
			if err != nil {
				return err
			}
			s.Env = maskEnv(s.Env, show)
			if a.json {
				return output.JSON(a.out, s)
			}
			if err := output.Fields(a.out,
				[2]string{"Name", s.Name}, [2]string{"ID", s.ID}, [2]string{"Status", s.Status},
				[2]string{"Image", s.Image}, [2]string{"Port", strconv.Itoa(s.Port)},
				[2]string{"Visibility", visibility(s.Public)},
				[2]string{"Public domain", domainField(s.PublicDomain, s.ID, s.Public)}, [2]string{"Private domain", s.PrivateDomain},
			); err != nil {
				return err
			}
			a.printEnv("Environment", s.Env)
			return nil
		},
	}
	showSecretsFlag(cmd, &show)
	return cmd
}

func (a *app) servicesCreate() *cobra.Command {
	var (
		image   string
		port    int
		domain  domainFlags
		visible visibilityFlags
		env     envFlags
	)
	cmd := &cobra.Command{
		Use:     "create <name>",
		Short:   "Create a service and print its ID",
		Example: "  tysoncloud services create web --image nginx:latest --port 80 --env LOG_LEVEL=info\n  tysoncloud services create cache --image redis:8 --port 6379 --private",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := errors.Join(requireName(args[0]), requirePort(port)); err != nil {
				return err
			}
			wanted := visible.wanted(cmd)
			if image == "" {
				return errors.New("--image can't be empty")
			}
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
			if isPrivate(wanted) {
				if err := requirePrivateServices(ctx, client); err != nil {
					return err
				}
			}
			return create(a, "service", args[0],
				func() ([]api.Service, error) { return client.Services(ctx, project.ID, a.env.ID) }, serviceKey,
				func() error {
					return client.CreateService(ctx, project.ID, api.ServiceCreate{
						Name: args[0], Image: image, Port: port, Domain: domainPayload(label), Env: envText, Public: wanted,
						EnvironmentID: a.env.ID,
					})
				},
				func(s api.Service) error {
					if !isPrivate(wanted) {
						return nil
					}
					return confirmPrivate(s.Name, s.Public)
				})
		},
	}
	cmd.Flags().StringVar(&image, "image", "", "Docker image")
	cmd.Flags().IntVar(&port, "port", 0, "port the container listens on")
	_ = cmd.MarkFlagRequired("image")
	_ = cmd.MarkFlagRequired("port")
	domain.register(cmd, false)
	visible.register(cmd, false)
	env.register(cmd, false)
	return cmd
}

func (a *app) servicesEdit() *cobra.Command {
	var (
		name, image string
		port        int
		domain      domainFlags
		visible     visibilityFlags
		env         envFlags
	)
	cmd := &cobra.Command{
		Use:               "edit <service>",
		Short:             "Change a service; anything you don't mention stays the same",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			wanted := visible.wanted(cmd)
			if !changed("name") && !changed("image") && !changed("port") && !domain.used(cmd) && wanted == nil && !env.used() {
				return errNothingToChange
			}

			ctx := cmd.Context()
			client, found, err := a.findService(ctx, args[0])
			if err != nil {
				return err
			}
			// The update replaces everything, and only the single-service
			// endpoint returns env, so merge into that.
			current, err := client.Service(ctx, found.ID)
			if err != nil {
				return err
			}

			if err := checkDomain(cmd, current.Name, current.Public, wanted); err != nil {
				return err
			}

			update := api.ServiceUpdate{Name: current.Name, Image: current.Image, Port: current.Port, Public: wanted}
			if changed("name") {
				update.Name = name
			}
			if changed("image") {
				update.Image = image
			}
			if changed("port") {
				if err := requirePort(port); err != nil {
					return err
				}
				update.Port = port
			}
			if err := requireName(update.Name); err != nil {
				return err
			}
			if update.Image == "" {
				return errors.New("--image can't be empty")
			}

			label, err := domain.label(cmd, customLabel(current.PublicDomain, current.ID))
			if err != nil {
				return err
			}
			update.Domain = domainPayload(label)

			vars, err := env.apply(current.Env)
			if err != nil {
				return err
			}
			if update.Env, err = a.formatEnv(vars); err != nil {
				return err
			}

			if isPrivate(wanted) {
				if err := requirePrivateServices(ctx, client); err != nil {
					return err
				}
			}
			if err := client.UpdateService(ctx, found.ProjectID, found.ID, update); err != nil {
				return err
			}
			if isPrivate(wanted) {
				saved, err := client.Service(ctx, found.ID)
				if err != nil {
					return fmt.Errorf("saved, but couldn't check that service %q is private: %w", update.Name, err)
				}
				if err := confirmPrivate(saved.Name, saved.Public); err != nil {
					return err
				}
			}
			a.message("Updated service %q.", update.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&image, "image", "", "Docker image")
	cmd.Flags().IntVar(&port, "port", 0, "port the container listens on")
	domain.register(cmd, true)
	visible.register(cmd, true)
	env.register(cmd, true)
	return cmd
}

func (a *app) servicesDelete() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:               "delete <service>",
		Short:             "Delete a service and its volume",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, service, err := a.findService(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := a.confirm(yes, fmt.Sprintf("Delete service %q (%s)%s and any volume attached to it?", service.Name, service.ID, a.where())); err != nil {
				return err
			}
			if err := client.DeleteService(cmd.Context(), service.ProjectID, service.ID); err != nil {
				return err
			}
			a.message("Deleted service %q.", service.Name)
			return nil
		},
	}
	yesFlag(cmd, &yes)
	return cmd
}

func (a *app) servicesLogs() *cobra.Command {
	var previous bool
	cmd := &cobra.Command{
		Use:               "logs <service>",
		Short:             "Follow a service's logs",
		Long:              logsHelp,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, service, err := a.findService(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if previous {
				if err := requirePreviousLogs(cmd.Context(), client); err != nil {
					return err
				}
				return client.ServiceLogs(cmd.Context(), service.ProjectID, service.ID, true, a.printLog)
			}
			return a.logsEnded(cmd.Context(), client.ServiceLogs(cmd.Context(), service.ProjectID, service.ID, false, a.printLog))
		},
	}
	previousFlag(cmd, &previous)
	return cmd
}
