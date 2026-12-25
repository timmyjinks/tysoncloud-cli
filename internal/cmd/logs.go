package cmd

import (
	"context"
	"encoding/json"
	"fmt"
)

const logsHelp = `Follow the logs until you press Ctrl-C or the server ends the stream, which it
does when the container stops. With --json, prints one JSON object per line.`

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
