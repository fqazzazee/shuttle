// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package tray

import (
	"context"
	"log/slog"
)

// notes shows the daemon's notes as toasts: on Windows the daemon has no
// one else to show them.
func notes(ctx context.Context, a Actions, log *slog.Logger) {
	icon, err := setUpToasts(a, a.Dir)
	if err != nil {
		log.Warn("notifications will not show", "error", err)
		return
	}
	go showNotes(ctx, icon, log)
}

// trayIcon is the icon for l as the notification area takes it: an .ico.
func trayIcon(l look) ([]byte, error) { return iconFor(l) }
