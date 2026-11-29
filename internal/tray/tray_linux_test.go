// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

//go:build !android

package tray

import (
	"bytes"
	"image/png"
	"testing"
)

// Each look is one PNG, the largest size, drawn as that look.
func TestTrayIcon(t *testing.T) {
	seen := map[string]look{}
	for _, l := range []look{lookIdle, lookSyncing, lookPaused, lookError, lookStopped} {
		b, err := trayIcon(l)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil || img.Bounds().Dx() != 64 || img.Bounds().Dy() != 64 {
			t.Fatalf("look %d: %v, %v; want a 64x64 PNG", l, img.Bounds(), err)
		}
		if other, ok := seen[string(b)]; ok {
			t.Errorf("looks %d and %d are the same icon", other, l)
		}
		seen[string(b)] = l
	}
}
