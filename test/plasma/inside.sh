#!/usr/bin/env bash
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0
#
# Runs inside run.sh's container, on its own session bus: see there.
set -euo pipefail

shuttle=/opt/shuttle/shuttle
export HOME=/tmp/home XDG_RUNTIME_DIR=/tmp/run
export XDG_CONFIG_HOME=$HOME/.config XDG_STATE_HOME=$HOME/.local/state
export XDG_CURRENT_DESKTOP=KDE KDE_FULL_SESSION=true QT_QPA_PLATFORM=wayland
mkdir -p "$HOME" "$XDG_CONFIG_HOME/shuttle" "$HOME/docs" /tmp/share
mkdir -m 700 "$XDG_RUNTIME_DIR"

step() { printf '\n== %s\n' "$*"; }
fail() {
	echo "FAIL: $*"
	exit 1
}
watcher() {
	gdbus call --session --dest org.kde.StatusNotifierWatcher --object-path /StatusNotifierWatcher \
		--method org.freedesktop.DBus.Properties.Get org.kde.StatusNotifierWatcher "$1" 2>/dev/null
}
# item <property>: the property of shuttle's item, as gdbus prints it.
item() {
	gdbus call --session --dest "$sender" --object-path /StatusNotifierItem \
		--method org.freedesktop.DBus.Properties.Get org.kde.StatusNotifierItem "$1" 2>/dev/null
}
# until_ <what> <command...>: wait up to 10 s for the command to succeed.
until_() {
	local what=$1
	shift
	for _ in $(seq 100); do "$@" >/dev/null 2>&1 && return 0; sleep 0.1; done
	fail "$what"
}
tip() { item ToolTip | grep -qF "'$1'"; }
listed() { watcher RegisteredStatusNotifierItems | grep -qF "'$sender/StatusNotifierItem'"; }

step "Plasma: KWin, kded6 and plasmashell"
kwin_wayland --virtual --width 1280 --height 800 --no-lockscreen --socket wayland-shuttle >/out/kwin.log 2>&1 &
until_ "KWin did not start" test -S "$XDG_RUNTIME_DIR/wayland-shuttle"
export WAYLAND_DISPLAY=wayland-shuttle
kded6 >/out/kded.log 2>&1 &
# Without the activity manager plasmashell runs but loads no panel: the
# tray applet would never be there to show the icon.
/usr/libexec/kactivitymanagerd >/out/kamd.log 2>&1 &
until_ "the activity manager did not start" \
	gdbus introspect --session --dest org.kde.ActivityManager --object-path /ActivityManager
# Qt logs to the journal when it can; there is none here.
QT_FORCE_STDERR_LOGGING=1 plasmashell >/out/plasmashell.log 2>&1 &
until_ "plasmashell loaded no panel with the system tray in it" sh -c "gdbus call --session --dest org.kde.plasmashell \
	--object-path /PlasmaShell --method org.kde.PlasmaShell.evaluateScript \
	'print(panels().some(p => p.widgets().some(w => w.type == \"org.kde.plasma.systemtray\")))' | grep -q true"
until_ "plasmashell's tray never registered with the watcher" \
	sh -c "gdbus call --session --dest org.kde.StatusNotifierWatcher --object-path /StatusNotifierWatcher \
		--method org.freedesktop.DBus.Properties.Get org.kde.StatusNotifierWatcher IsStatusNotifierHostRegistered | grep -q true"
echo "plasmashell $(plasmashell --version 2>/dev/null | awk '{print $2}'), its panel and tray up"

step "no daemon: the icon, greyed, in Plasma's tray"
"$shuttle" tray >/out/tray.log 2>&1 &
tray=$!
until_ "shuttle tray never registered" sh -c "gdbus call --session --dest org.kde.StatusNotifierWatcher \
	--object-path /StatusNotifierWatcher --method org.freedesktop.DBus.Properties.Get \
	org.kde.StatusNotifierWatcher RegisteredStatusNotifierItems | grep -q StatusNotifierItem"
sender=$(watcher RegisteredStatusNotifierItems | grep -o "':[0-9.]*/StatusNotifierItem'" | head -1 | tr -d "'")
sender=${sender%/StatusNotifierItem}
item Id | grep -qF "'Shuttle'" || fail "Id: $(item Id)"
until_ "the tooltip never said no daemon: $(item ToolTip)" tip "shuttle: the daemon is not running"

step "the daemon starts: up to date"
cat >"$XDG_CONFIG_HOME/shuttle/config.toml" <<CFG
[shares.disk]
type = "path"
path = "/tmp/share"

[shuttles.docs]
mode = "push"
local = "$HOME/docs"
remote = "disk:"
CFG
"$shuttle" daemon >/out/daemon.log 2>&1 &
daemon=$!
until_ "the tooltip never said up to date: $(item ToolTip)" tip "shuttle: up to date"

step "paused from the command line: paused"
"$shuttle" pause >/dev/null
until_ "the tooltip never said paused: $(item ToolTip)" tip "shuttle: paused"

step "a second icon leaves the first"
"$shuttle" tray 2>&1 | grep -q "the icon is shown already" || fail "a second icon did not leave"
listed || fail "the first icon is gone from the tray"

step "Plasma still standing, and the icon leaves its tray when it quits"
pgrep -x plasmashell >/dev/null || fail "plasmashell is gone"
kill "$tray"
wait "$tray" || true
until_ "the icon is still in the tray after it quit" sh -c "! gdbus call --session --dest org.kde.StatusNotifierWatcher \
	--object-path /StatusNotifierWatcher --method org.freedesktop.DBus.Properties.Get \
	org.kde.StatusNotifierWatcher RegisteredStatusNotifierItems | grep -qF '$sender/'"
kill "$daemon"
echo
echo "ok: shuttle's icon in Plasma's tray"
