// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

//go:build !android

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/fqazzazee/shuttle/internal/config"
	"github.com/fqazzazee/shuttle/internal/daemon"
	"github.com/fqazzazee/shuttle/internal/tray"
)

// trayName is held on the session bus while the icon shows: one icon per
// session. Nothing calls it.
const trayName = "io.github.fqazzazee.Shuttle.Tray"

// runTray shows shuttle's icon in the panel's tray, through
// StatusNotifierItem, until the user quits it. One per session: a second one
// leaves quietly. Under GNOME the extension is the icon; this one shows only
// where the panel hosts StatusNotifierItems.
func runTray(ctx context.Context, stderr io.Writer) int {
	log := slog.New(slog.NewTextHandler(stderr, nil))
	paths, err := daemon.DefaultPaths()
	if err != nil {
		log.Error("the icon", "error", err)
		return 1
	}
	// The connection fyne.io/systray shows the icon on, and closes after.
	conn, err := dbus.SessionBus()
	if err != nil {
		log.Error("connecting to the session bus", "error", err)
		return 1
	}
	reply, err := conn.RequestName(trayName, dbus.NameFlagDoNotQueue)
	if err != nil {
		log.Error("the icon", "error", err)
		return 1
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		log.Info("the icon is shown already")
		return 0
	}
	log.Info("showing the icon")
	tray.Run(ctx, tray.Actions{
		Open:  func(tab string) { openInTerminal(configuredTerminal(paths.Config), tab, log) },
		Start: startService,
	}, log)
	log.Info("the icon is gone")
	return 0
}

// configuredTerminal is the config file's terminal, read when it is needed
// so an edit counts; nil, the first terminal found, if the file does not
// load.
func configuredTerminal(path string) []string {
	cfg, err := config.Load(path)
	if err != nil {
		return nil
	}
	return cfg.Terminal
}

// startService starts the daemon's user service, as the README says to.
func startService() error {
	out, err := exec.Command("systemctl", "--user", "start", "shuttle.service").CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl --user start shuttle: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
