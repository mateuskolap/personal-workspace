// Comando ws: instala e gerencia o ambiente de trabalho.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mateuskolap/personal-workspace/internal/cli"
	"github.com/mateuskolap/personal-workspace/internal/core"
	"github.com/mateuskolap/personal-workspace/internal/tui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ws:", err)
		os.Exit(1)
	}
}

func run() error {
	if os.Geteuid() == 0 && os.Getenv("SUDO_USER") != "" {
		return fmt.Errorf("rode sem sudo; o ws pede a senha quando precisar")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	e, err := core.NewEnv(ctx)
	if err != nil {
		return err
	}
	defer e.Close()
	if len(os.Args) == 1 && cli.IsTerminal(os.Stdin) && cli.IsTerminal(os.Stdout) {
		return tui.Run(ctx, e)
	}
	return cli.Run(ctx, e, os.Args[1:])
}
