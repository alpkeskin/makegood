// Command makegood runs the operations of AI agents as transactions.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/alpkeskin/makegood/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() { <-ctx.Done(); stop() }() // a second signal ends the process at once
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
