// Command psync-app is the psync desktop app: a tray icon showing the sync
// state, and a window with a sidebar of the parent folders and their
// projects, a Home page of what needs attention, and Settings for
// devices, folders, global rules, the trash, the rule history and
// diagnostics, on this machine or on a headless peer that granted it
// admin.
//
// It is built with cgo and GL (Fyne), apart from the pure-Go daemon and
// CLI, psync, and only ever talks to its own machine's daemon, on the
// daemon's unix socket. Its GUI lives in internal/appui and its logic in
// internal/app.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	fyneapp "fyne.io/fyne/v2/app"
	"github.com/hugowetterberg/psync/internal/app"
	"github.com/hugowetterberg/psync/internal/appui"
	"github.com/hugowetterberg/psync/internal/config"
	"github.com/hugowetterberg/psync/internal/version"
	"github.com/urfave/cli/v3"
)

// appID identifies the app to Fyne, which keeps its preferences under it.
const appID = "se.wetterberg.psync"

func main() {
	err := command().Run(context.Background(), os.Args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "psync-app:", err)
		os.Exit(1)
	}
}

func command() *cli.Command {
	return &cli.Command{
		Name:    "psync-app",
		Usage:   "the psync desktop app",
		Version: version.Get(),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "state-dir",
				Usage:   "the daemon's state directory, which locates its socket when $XDG_RUNTIME_DIR is unset",
				Sources: cli.EnvVars(config.EnvStateDir),
			},
			&cli.StringFlag{
				Name:    "socket",
				Usage:   "the daemon's local API socket (default $XDG_RUNTIME_DIR/psync/psync.sock)",
				Sources: cli.EnvVars(config.EnvSocket),
			},
			&cli.StringFlag{
				Name:    "remote",
				Usage:   "manage this peer (an ID prefix) at first instead of this machine",
				Sources: cli.EnvVars("PSYNC_REMOTE"),
			},
			&cli.DurationFlag{
				Name:    "poll-interval",
				Usage:   "how long the tray waits before trying a stopped daemon again",
				Value:   app.DefaultPollInterval,
				Sources: cli.EnvVars("PSYNC_POLL_INTERVAL"),
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			cfg, err := config.Config{
				StateDir:   cmd.String("state-dir"),
				SocketPath: cmd.String("socket"),
			}.Resolve()
			if err != nil {
				return fmt.Errorf("locate the daemon: %w", err)
			}

			appui.Run(ctx, fyneapp.NewWithID(appID), appui.Options{
				SocketPath:   cfg.SocketPath,
				Remote:       cmd.String("remote"),
				PollInterval: max(cmd.Duration("poll-interval"), 200*time.Millisecond),
			})

			return nil
		},
	}
}
