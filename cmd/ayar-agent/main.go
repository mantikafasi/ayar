// Command ayar-agent connects a server to the settings dashboard: a settings
// page for the host, local commands run when settings change (hooks) or when
// a button is pressed (actions), and host metrics on the Stats tab.
//
// Everything it can run is listed in its local config file; the dashboard
// only sends values and action ids. See cmd/ayar-agent/README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/mantikafasi/ayar/internal/agent"
)

const usage = `ayar-agent: host agent for the ayar settings dashboard

Usage:
  ayar-agent run   [-config FILE] [-debug]   connect and work until stopped
  ayar-agent check [-config FILE]            validate the config and exit
  ayar-agent version                         print the version

The config defaults to ` + agent.DefaultConfigPath + `. The API key comes from
the AYAR_KEY environment variable, or key_file / key in the config.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "version", "-version", "--version":
		fmt.Println("ayar-agent", agent.Version)
	case "run", "check":
		fs := flag.NewFlagSet(cmd, flag.ExitOnError)
		path := fs.String("config", agent.DefaultConfigPath, "config file")
		debug := fs.Bool("debug", false, "log debug messages")
		fs.Parse(args)
		if fs.NArg() > 0 {
			fmt.Fprintf(os.Stderr, "ayar-agent %s: unexpected argument %q\n", cmd, fs.Arg(0))
			os.Exit(2)
		}
		os.Exit(runOrCheck(cmd, *path, *debug))
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "ayar-agent: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
}

func runOrCheck(cmd, path string, debug bool) int {
	cfg, err := agent.Load(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ayar-agent: %s:\n", path)
		for _, e := range splitJoined(err) {
			fmt.Fprintf(os.Stderr, "  - %v\n", e)
		}
		return 1
	}
	if cmd == "check" {
		for _, w := range cfg.Warnings {
			fmt.Printf("warning: %s\n", w)
		}
		fmt.Printf("%s: OK (%s)\n", cfg.Path, cfg.Summary())
		return 0
	}

	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	for _, w := range cfg.Warnings {
		log.Warn("config", "warning", w)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := agent.Run(ctx, cfg, log); err != nil {
		log.Error("ayar-agent stopped", "err", err)
		return 1
	}
	return 0
}

// splitJoined lists the errors inside an errors.Join.
func splitJoined(err error) []error {
	var j interface{ Unwrap() []error }
	if errors.As(err, &j) {
		return j.Unwrap()
	}
	return []error{err}
}
