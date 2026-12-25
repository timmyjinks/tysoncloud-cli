package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/timmyjinks/tysoncloud-cli/internal/cmd"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cmd.Main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
