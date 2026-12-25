package cmd

import (
	"errors"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

const domainPrefix = "tc-"

var domainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// customLabel gets <label> out of a tc-<label>.… hostname. It returns "" for a
// generated domain, which is tc-<service ID>.… (or has no tc- prefix at all).
func customLabel(publicDomain, serviceID string) string {
	label, ok := strings.CutPrefix(strings.TrimSpace(publicDomain), domainPrefix)
	if !ok {
		return ""
	}
	label, _, _ = strings.Cut(label, ".")
	if label == serviceID {
		return ""
	}
	return label
}

// domainPayload is how a label is sent. The API strips one tc- prefix, so a
// label that itself starts with it needs a spare one.
func domainPayload(label string) *string {
	if label == "" {
		return nil
	}
	if strings.HasPrefix(label, domainPrefix) {
		label = domainPrefix + label
	}
	return &label
}

// parseDomain reads --domain, which may be a label or a whole hostname, the way
// the API does.
func parseDomain(raw string) (string, error) {
	label := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), domainPrefix)
	label, _, _ = strings.Cut(label, ".")
	if !domainLabel.MatchString(label) {
		return "", errors.New("--domain must be 1-63 lowercase letters, numbers and hyphens, and can't start or end with a hyphen")
	}
	return label, nil
}

type domainFlags struct {
	domain string
	reset  bool
}

func (f *domainFlags) register(cmd *cobra.Command, edit bool) {
	cmd.Flags().StringVar(&f.domain, "domain", "", "custom domain label; \"shop\" gives tc-shop.tysonjenkins.dev")
	if edit {
		cmd.Flags().BoolVar(&f.reset, "no-domain", false, "go back to the generated domain")
		cmd.MarkFlagsMutuallyExclusive("domain", "no-domain")
	}
}

func (f *domainFlags) used(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("domain") || f.reset
}

// label applies the flags to the current custom label ("" for generated).
func (f *domainFlags) label(cmd *cobra.Command, current string) (string, error) {
	if f.reset {
		return "", nil
	}
	if cmd.Flags().Changed("domain") {
		return parseDomain(f.domain)
	}
	return current, nil
}
