// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

//go:build !windows && (!linux || android)

package main

import (
	"context"
	"fmt"
	"io"
)

// runTray says there is no icon here.
func runTray(_ context.Context, stderr io.Writer) int {
	fmt.Fprintln(stderr, "shuttle tray: shuttle has no icon on this system")
	return 2
}
