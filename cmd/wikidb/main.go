// Command wikidb migrates wiki databases, defines wiki vocabulary, serves
// wiki tools over MCP, and runs a local read-only web viewer.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/mhpenta/wikidb/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
