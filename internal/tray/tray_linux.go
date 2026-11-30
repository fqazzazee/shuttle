// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

//go:build !android

package tray

import (
	"bytes"
	"context"
	"image/png"
	"log/slog"
)

// notes does nothing: the daemon sends its own notifications here, through
// org.freedesktop.Notifications.
func notes(context.Context, Actions, *slog.Logger) {}

// trayIcon is the icon for l as a StatusNotifierItem takes it through
// fyne.io/systray: one image, a PNG. The largest size; the panel scales it.
func trayIcon(l look) ([]byte, error) {
	f, err := icons.Open("icons/shuttle-64.png")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	base, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := png.Encode(&b, drawLook(base, l)); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
