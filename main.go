// Command purego-lint checks that a Go module is pure Go.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/aethiopicuschan/purego-lint/internal/cli"
)

func main() {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "purego-lint: %v\n", err)
		os.Exit(cli.ExitError)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Run(ctx, dir, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
