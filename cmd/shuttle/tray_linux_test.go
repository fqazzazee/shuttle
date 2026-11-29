// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

//go:build !android

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/fqazzazee/shuttle/internal/bus"
)

// watcher is a panel's tray as far as an item sees it: the
// StatusNotifierWatcher it registers with.
type watcher chan string

func (w watcher) RegisterStatusNotifierItem(sender dbus.Sender, path string) *dbus.Error {
	w <- string(sender) + path
	return nil
}

// `shuttle tray` registers with the panel's tray, its icon and tooltip
// follow the daemon (none yet, then up to date, then paused), a second one
// leaves the first alone, and it ends with its context.
func TestTrayOnLinux(t *testing.T) {
	privateSessionBus(t)
	dir := t.TempDir()
	isolate(t, dir)
	cfg := fmt.Sprintf("[shares.m]\ntype = \"path\"\npath = %q\n[shuttles.s]\nmode = \"push\"\nlocal = %q\nremote = \"m:\"\n", t.TempDir(), t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "shuttle"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shuttle", "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	registered := make(watcher, 4)
	if err := conn.Export(registered, "/StatusNotifierWatcher", "org.kde.StatusNotifierWatcher"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.RequestName("org.kde.StatusNotifierWatcher", dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var trayErr bytes.Buffer
	shown := make(chan int, 1)
	go func() { shown <- run(ctx, []string{"tray"}, &bytes.Buffer{}, &trayErr) }()

	var item dbus.BusObject
	select {
	case got := <-registered:
		sender, path, ok := strings.Cut(got, "/")
		if !ok || path != "StatusNotifierItem" {
			t.Fatalf("registered %q, want a sender and /StatusNotifierItem", got)
		}
		item = conn.Object(sender, "/StatusNotifierItem")
	case <-time.After(10 * time.Second):
		t.Fatalf("the icon never registered with the watcher:\n%s", trayErr.String())
	}
	prop := func(name string) dbus.Variant {
		v, err := item.GetProperty("org.kde.StatusNotifierItem." + name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return v
	}
	if id := prop("Id").Value(); id != "Shuttle" {
		t.Errorf("Id = %v, want Shuttle: Plasma keeps the user's choice to show or hide it by Id", id)
	}
	// What Plasma reads: (width, height, ARGB bytes), widths as int32.
	if sig := prop("IconPixmap").Signature().String(); sig != "a(iiay)" {
		t.Errorf("IconPixmap's signature = %s, want a(iiay)", sig)
	}
	// waitFor waits for the tooltip to say want, and returns the icon then.
	waitFor := func(want string) string {
		t.Helper()
		var tip string
		for range 100 {
			if v, ok := prop("ToolTip").Value().([]any); ok && len(v) == 4 {
				tip, _ = v[2].(string)
			}
			if tip == want {
				return prop("IconPixmap").String()
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("tooltip = %q, want %q:\n%s", tip, want, trayErr.String())
		return ""
	}
	stopped := waitFor("shuttle: the daemon is not running")

	dctx, stop := context.WithCancel(context.Background())
	var daemonErr bytes.Buffer
	ran := make(chan int, 1)
	go func() { ran <- run(dctx, []string{"daemon"}, &bytes.Buffer{}, &daemonErr) }()
	defer func() {
		stop()
		if code := <-ran; code != 0 {
			t.Errorf("daemon exit code %d:\n%s", code, daemonErr.String())
		}
	}()
	idle := waitFor("shuttle: up to date")
	if idle == stopped {
		t.Error("the icon looks the same with the daemon running as without one")
	}

	c, err := bus.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetPaused(context.Background(), "", true); err != nil {
		t.Fatal(err)
	}
	if paused := waitFor("shuttle: paused"); paused == idle || paused == stopped {
		t.Error("the icon looks the same paused as up to date or stopped")
	}

	var second bytes.Buffer
	if code := run(ctx, []string{"tray"}, &bytes.Buffer{}, &second); code != 0 || !strings.Contains(second.String(), "the icon is shown already") {
		t.Errorf("a second icon: exit %d, %q; want 0, shown already", code, second.String())
	}
	if _, err := item.GetProperty("org.kde.StatusNotifierItem.Id"); err != nil {
		t.Errorf("the first icon is gone after a second one started: %v", err)
	}

	cancel()
	select {
	case code := <-shown:
		if code != 0 {
			t.Errorf("tray exit code %d:\n%s", code, trayErr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the icon did not end with its context")
	}
}
