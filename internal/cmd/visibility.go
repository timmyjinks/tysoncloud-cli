package cmd

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
)

var errNoPrivateServices = errors.New("this TYSONCLOUD API doesn't support private services yet, so the service would be public; nothing was changed")

type visibilityFlags struct {
	private, public bool
}

// register goes after the domain flags, which it refers to.
func (f *visibilityFlags) register(cmd *cobra.Command, edit bool) {
	cmd.Flags().BoolVar(&f.private, "private", false, "no public domain; still reachable inside the project and with 'proxy' and 'ssh'")
	cmd.MarkFlagsMutuallyExclusive("private", "domain")
	if edit {
		cmd.Flags().BoolVar(&f.public, "public", false, "turn the public domain back on")
		cmd.MarkFlagsMutuallyExclusive("private", "public")
	}
}

// wanted is nil when neither flag is given, which leaves the service as it is.
func (f *visibilityFlags) wanted(cmd *cobra.Command) *bool {
	public := f.public
	if cmd.Flags().Changed("private") {
		public = !f.private
	} else if !cmd.Flags().Changed("public") {
		return nil
	}
	return &public
}

// requirePrivateServices stops before anything is sent to an API that would
// ignore the option and make the service public.
func requirePrivateServices(ctx context.Context, client *api.Client) error {
	features, err := client.Features(ctx)
	if err == nil && !features.PrivateServices {
		return errNoPrivateServices
	}
	return err
}

// checkDomain refuses --domain on a service that is or will be private, where it
// does nothing.
func checkDomain(cmd *cobra.Command, name string, current, wanted *bool) error {
	if wanted == nil {
		wanted = current
	}
	if cmd.Flags().Changed("domain") && isPrivate(wanted) {
		return fmt.Errorf("service %q is private; add --public to give it a domain", name)
	}
	return nil
}

func isPrivate(public *bool) bool { return public != nil && !*public }

// confirmPrivate makes sure the API did what was asked, since showing a public
// service as private would be worse than an error.
func confirmPrivate(name string, public *bool) error {
	if isPrivate(public) {
		return nil
	}
	return fmt.Errorf("service %q was saved, but the API reports it as public; make it private with `edit --private` or delete it", name)
}

func visibility(public *bool) string {
	if isPrivate(public) {
		return "private"
	}
	return "public"
}

// domainCell is the DOMAIN column in lists.
func domainCell(domain string, public *bool) string {
	if isPrivate(public) {
		return "(private)"
	}
	return domain
}

func domainField(domain, id string, public *bool) string {
	if !isPrivate(public) {
		return domain
	}
	if customLabel(domain, id) != "" {
		return "none (" + domain + " is reserved)"
	}
	return "none"
}
