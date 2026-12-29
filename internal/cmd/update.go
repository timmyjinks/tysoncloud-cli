package cmd

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
	"github.com/timmyjinks/tysoncloud-cli/internal/update"
)

func (a *app) updateCmd() *cobra.Command {
	var check, force bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update tysoncloud to the latest release",
		Long: `Update tysoncloud to the latest release.

Downloads the release from GitHub, checks it against the release's checksums and
replaces this binary with it. You don't need to be logged in.

Builds that aren't a release are only replaced with --force.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if check {
				return a.checkUpdate(cmd.Context(), config.Version)
			}
			return a.update(cmd.Context(), config.Version, force)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only show whether there is a newer release")
	cmd.Flags().BoolVar(&force, "force", false, "install the latest release whatever this build is")
	cmd.MarkFlagsMutuallyExclusive("check", "force")
	return cmd
}

func (a *app) checkUpdate(ctx context.Context, current string) error {
	latest, err := a.updater.Latest(ctx)
	if err != nil {
		return interrupted(ctx, err)
	}
	newer := update.Newer(latest, current)
	if a.json {
		return output.JSON(a.out, struct {
			Current         string `json:"current"`
			Latest          string `json:"latest"`
			UpdateAvailable bool   `json:"update_available"`
		}{current, latest, newer})
	}
	switch {
	case !update.IsRelease(current):
		_, err = fmt.Fprintf(a.out, "This build (%s) isn't a release. The latest release is %s.\n", current, latest)
	case newer:
		_, err = fmt.Fprintf(a.out, "%s is available; you have %s. Run `tysoncloud update` to install it.\n", latest, current)
	default:
		_, err = fmt.Fprintf(a.out, "Already up to date (%s).\n", current)
	}
	return err
}

func (a *app) update(ctx context.Context, current string, force bool) error {
	if !force && !update.IsRelease(current) {
		return fmt.Errorf("this build (%s) isn't a release; pass --force to replace it with the latest one", current)
	}
	latest, err := a.updater.Latest(ctx)
	if err != nil {
		return interrupted(ctx, err)
	}
	if !force && !update.Newer(latest, current) {
		a.message("Already up to date (%s).", current)
		return nil
	}

	a.message("Downloading %s...", latest)
	path, err := a.updater.Install(ctx, latest)
	var denied *update.PermissionError
	if errors.As(err, &denied) {
		if a.updater.OS == "windows" {
			return fmt.Errorf("%w; run this again as an administrator", err)
		}
		flag := ""
		if force {
			flag = " --force"
		}
		return fmt.Errorf("%w; run `sudo %s update%s`", err, denied.Path, flag)
	}
	if err != nil {
		return interrupted(ctx, err)
	}
	a.message("Updated %s from %s to %s.", path, current, latest)
	return nil
}

// interrupted returns the bare context error after Ctrl-C, which run reports
// as an interruption.
func interrupted(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
