package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/timmyjinks/tysoncloud-cli/internal/api"
)

var errNoPreviousLogs = errors.New("this TysonCloud API can't show previous logs yet; leave out --previous for the live logs")

func previousFlag(cmd *cobra.Command, previous *bool) {
	cmd.Flags().BoolVar(previous, "previous", false, "show the output from before the container last stopped")
}

// requirePreviousLogs stops before an API that would ignore the option sends
// live logs as if they were previous ones.
func requirePreviousLogs(ctx context.Context, client *api.Client) error {
	features, err := client.Features(ctx)
	if err == nil && !features.PreviousLogs {
		return errNoPreviousLogs
	}
	return err
}

const logsHelp = `Follow the logs until you press Ctrl-C or the server ends the stream, which it
does when the container stops. With --json, prints one JSON object per line.

If the container has crashed, shows why and the last lines it printed instead.
--previous prints what it printed before it last stopped, then exits, which
helps once it has recovered. Output from before the latest deploy isn't kept.`

func (a *app) printLog(line string) error {
	if a.json {
		enc := json.NewEncoder(a.out)
		enc.SetEscapeHTML(false)
		return enc.Encode(map[string]string{"message": line})
	}
	_, err := fmt.Fprintln(a.out, line)
	return err
}

func (a *app) logsEnded(ctx context.Context, err error) error {
	if err == nil && ctx.Err() == nil {
		a.message("The server ended the log stream.")
	}
	return err
}
