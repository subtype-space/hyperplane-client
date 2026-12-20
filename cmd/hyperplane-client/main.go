package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/subtype-space/hyperplane-client/internal/auth"
	"github.com/subtype-space/hyperplane-client/internal/config"
	"github.com/subtype-space/hyperplane-client/internal/hpc"
	"github.com/subtype-space/hyperplane-client/internal/setup"
)

// Build defines version variable here
var (
	Version = "preview"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "status" {
		if err := setup.Status(Version); err != nil {
			fmt.Fprintln(os.Stderr, "hpc status:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "setup" {
		if err := setup.Run(os.Args[2:]); err != nil {
			if err != flag.ErrHelp {
				fmt.Fprintln(os.Stderr, "hpc setup:", err)
			}
			os.Exit(1)
		}
		return
	}
	flag.Usage = usage

	showVersion := flag.Bool("version", false, "Show version information and exit")

	// load the rest of the flags
	cfg := config.Load()
	// set version
	cfg.Version = Version

	if *showVersion {
		fmt.Println(Version)
		return
	}

	if invocationID := os.Getenv("INVOCATION_ID"); invocationID != "" {
		slog.Info("running under systemd supervision", "invocation_id", invocationID)
	} else {
		slog.Warn("not running under systemd: this is a separate client in the foreground, and the service is not affected. To see the service: hpc status")
	}

	token, err := auth.Token(cfg)
	if err != nil {
		slog.Error("could not get auth token", "error", err)
		os.Exit(1)
	}
	cfg.AuthToken = token

	// Wrap context with signal handling
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	c := hpc.New(cfg)
	// run hpc on loop
	if err := c.Run(ctx); err != nil && ctx.Err() == nil {
		slog.Error("hpc exited with error", "error", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `Usage: hpc [options]
       sudo hpc setup [options] SERVER_URL   (configure the system service, see hpc setup -h)
       hpc setup [options] SERVER_URL        (as a user: configure your user service)
       hpc status                            (the service's state, settings and last heartbeat)

Without a command, hpc runs a client in the foreground. The service runs the same way under systemd.

hyperplane-client (hpc) reports this machine to the hyperplane control plane. Every heartbeat it sends
CPU, memory and disk usage, and with --docker the Docker container list.

hpc only dials out. It does not listen on a port, and the control plane cannot send it commands.
With --docker, hyperplane can also ask for the recent logs of a container on this machine.

Options:
`)
	flag.PrintDefaults()
}
