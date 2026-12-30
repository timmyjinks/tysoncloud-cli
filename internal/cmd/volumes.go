package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

func (a *app) volumesCmd() *cobra.Command {
	c := group("volumes", "Manage the volume attached to a service",
		a.volumesGet(), a.volumesAttach(), a.volumesDetach())
	c.Aliases = []string{"volume"}
	a.environmentFlag(c)
	return c
}

func (a *app) volumesGet() *cobra.Command {
	return &cobra.Command{
		Use:               "get <service>",
		Short:             "Show a service's volume",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, service, err := a.findService(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			volume, err := client.Volume(cmd.Context(), service.ID)
			if err != nil {
				return err
			}
			if a.json {
				return output.JSON(a.out, volume)
			}
			return output.Fields(a.out,
				[2]string{"Service", service.Name}, [2]string{"ID", volume.ID},
				[2]string{"Mount path", volume.MountPath}, [2]string{"Storage", gigabytes(volume.StorageGB)})
		},
	}
}

func (a *app) volumesAttach() *cobra.Command {
	var mountPath string
	var storage int
	cmd := &cobra.Command{
		Use:               "attach <service>",
		Short:             "Create a volume and attach it to a service",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !strings.HasPrefix(mountPath, "/") {
				return errors.New("--mount-path must be an absolute path such as /data")
			}
			if storage < 1 {
				return errors.New("--storage must be 1 or more")
			}
			ctx := cmd.Context()
			client, service, err := a.findService(ctx, args[0])
			if err != nil {
				return err
			}
			if existing, err := client.Volume(ctx, service.ID); err == nil {
				return fmt.Errorf("service %q already has a volume at %s; a service can only have one", service.Name, existing.MountPath)
			} else if !api.IsNotFound(err) {
				return err
			}
			if err := client.AttachVolume(ctx, service.ProjectID, service.ID, api.VolumeCreate{MountPath: mountPath, StorageGB: storage}); err != nil {
				return err
			}
			a.message("Attached a %s volume to service %q at %s.", gigabytes(storage), service.Name, mountPath)
			return nil
		},
	}
	cmd.Flags().StringVar(&mountPath, "mount-path", "", "where the volume appears in the container")
	cmd.Flags().IntVar(&storage, "storage", 0, "storage in GB")
	_ = cmd.MarkFlagRequired("mount-path")
	_ = cmd.MarkFlagRequired("storage")
	return cmd
}

func (a *app) volumesDetach() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:               "detach <service>",
		Short:             "Detach a service's volume and delete its data",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeServices,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, service, err := a.findService(ctx, args[0])
			if err != nil {
				return err
			}
			volume, err := client.Volume(ctx, service.ID)
			if err != nil {
				return err
			}
			if err := a.confirm(yes, fmt.Sprintf("Detach the volume at %s from service %q%s and delete its data?", volume.MountPath, service.Name, a.where())); err != nil {
				return err
			}
			if err := client.DetachVolume(ctx, service.ProjectID, service.ID); err != nil {
				return err
			}
			a.message("Detached the volume from service %q.", service.Name)
			return nil
		},
	}
	yesFlag(cmd, &yes)
	return cmd
}
