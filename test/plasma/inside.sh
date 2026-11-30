#!/usr/bin/env bash
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0
#
# Runs inside run.sh's container, on its own session bus: see there.
set -euo pipefail

shuttle=/opt/shuttle/shuttle
export HOME=/tmp/home XDG_RUNTIME_DIR=/tmp/run
export XDG_CONFIG_HOME=$HOME/.config XDG_STATE_HOME=$HOME/.local/state
export XDG_CURRENT_DESKTOP=KDE KDE_FULL_SESSION=true QT_QPA_PLATFORM=wayland
# The plasmoid says what it shows in its own category, off in a user's
# session: turned on here.
export QT_LOGGING_RULES="io.github.fqazzazee.shuttle.debug=true"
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

step "the plasmoid: lint, and installed before Plasma starts"
# Warnings fail: an unknown property or import is only a warning to qmllint.
/usr/lib64/qt6/bin/qmllint -I /usr/lib64/qt6/qml --max-warnings 0 /opt/shuttle/plasmoid/contents/ui/main.qml ||
	fail "qmllint"
kpackagetool6 -t Plasma/Applet -i /opt/shuttle/plasmoid >/out/kpackagetool.log 2>&1 || fail "kpackagetool6 did not install it"
# Open shuttle launches this desktop file: here, a stand-in that leaves a
# mark. In place before kded6 starts, so KService knows it from the first.
mkdir -p "$HOME/.local/share/applications"
cat >"$HOME/.local/share/applications/io.github.fqazzazee.Shuttle.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=Shuttle
Exec=touch /tmp/opened
Terminal=false
DESKTOP
# shows <state>: wait until the plasmoid says it shows that state.
shows() {
	until_ "the plasmoid never showed $1: $(grep -o 'shuttle plasmoid: .*' /out/plasmashell.log | tail -1)" \
		sh -c "grep -o 'shuttle plasmoid: .*' /out/plasmashell.log | tail -1 | grep -qx 'shuttle plasmoid: $1'"
}
# lists <name=state,...>: wait until the plasmoid's popup lists those.
lists() {
	until_ "the plasmoid never listed $1: $(grep -o 'shuttle plasmoid rows: .*' /out/plasmashell.log | tail -1)" \
		sh -c "grep -o 'shuttle plasmoid rows: .*' /out/plasmashell.log | tail -1 | grep -qx 'shuttle plasmoid rows: $1'"
}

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

step "no daemon: the icon, greyed, and the plasmoid, in Plasma's tray"
"$shuttle" tray >/out/tray.log 2>&1 &
tray=$!
until_ "shuttle tray never registered" sh -c "gdbus call --session --dest org.kde.StatusNotifierWatcher \
	--object-path /StatusNotifierWatcher --method org.freedesktop.DBus.Properties.Get \
	org.kde.StatusNotifierWatcher RegisteredStatusNotifierItems | grep -q StatusNotifierItem"
sender=$(watcher RegisteredStatusNotifierItems | grep -o "':[0-9.]*/StatusNotifierItem'" | head -1 | tr -d "'")
sender=${sender%/StatusNotifierItem}
item Id | grep -qF "'Shuttle'" || fail "Id: $(item Id)"
until_ "the tooltip never said no daemon: $(item ToolTip)" tip "shuttle: the daemon is not running"
# In the tray by itself, nobody having added it: not running.
shows not-running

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
shows idle
lists docs=idle

step "paused from the command line: paused"
"$shuttle" pause >/dev/null
until_ "the tooltip never said paused: $(item ToolTip)" tip "shuttle: paused"
shows paused
lists docs=paused

step "Open shuttle: what the plasmoid runs launches the app by its desktop file"
# A click cannot be made here; plasmoid/test pins the command to this one.
kstart --application io.github.fqazzazee.Shuttle >/out/kstart.log 2>&1 || fail "kstart: $(cat /out/kstart.log)"
until_ "kstart did not launch the app" test -f /tmp/opened

step "the plasmoid's controls, as it sends them, through Plasma's D-Bus module"
# control <args>: one request as the plasmoid's switches and buttons make it.
control() {
	QT_QPA_PLATFORM=offscreen /usr/lib64/qt6/bin/qml /opt/shuttle/controls.qml -- "$@" >>/out/controls.log 2>&1 ||
		fail "the daemon refused $*: $(tail -1 /out/controls.log)"
}
# shuttle_is <state>: wait until `shuttle status` gives docs that state.
shuttle_is() {
	until_ "docs never became $1: $("$shuttle" status)" \
		sh -c "'$shuttle' status | awk '\$1 == \"docs\" && \$4 == \"$1\" { f = 1 } END { exit !f }'"
}
control setPaused "" false # All shuttles, on
shows idle
control setPaused docs true # its switch, off
shuttle_is paused
lists docs=paused
control setPaused docs false # its switch, on
shuttle_is idle
lists docs=idle
echo "new" >"$HOME/docs/new.txt"
control syncNow docs # Sync now
until_ "Sync now did not sync" test -f /tmp/share/new.txt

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
echo "ok: shuttle's icon and plasmoid in Plasma's tray"
