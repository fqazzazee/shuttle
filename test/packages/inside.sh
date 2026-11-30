#!/usr/bin/env bash
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0
#
# Runs in a throwaway container from run.sh: see there.
set -euo pipefail

pkg=$1
ext=/usr/share/gnome-shell/extensions/shuttle@fqazzazee.github.io
unit=/usr/lib/systemd/user/shuttle.service
desktop=/usr/share/applications/io.github.fqazzazee.Shuttle.desktop
autostart=/etc/xdg/autostart/io.github.fqazzazee.Shuttle.Tray.desktop
plasmoid=/usr/share/plasma/plasmoids/io.github.fqazzazee.shuttle
icon=/usr/share/icons/hicolor/scalable/apps/io.github.fqazzazee.Shuttle.svg
symbolic=/usr/share/icons/hicolor/symbolic/apps/io.github.fqazzazee.Shuttle-symbolic.svg
fail() {
	echo "FAIL: $*"
	exit 1
}
# same <a> <b>: the two files have the same contents (sha256sum: the images
# may not have cmp).
same() { [ "$(sha256sum <"$1")" = "$(sha256sum <"$2")" ]; }
# sums <dir>: every file under dir with its checksum, by path.
sums() { (cd "$1" && find . -path ./test -prune -o -type f -print | sort | xargs sha256sum); }

case $pkg in
*.rpm)
	install() { dnf -y -q install "$pkg"; }
	remove() { dnf -y -q remove shuttle; }
	;;
*.deb)
	install() { apt-get -qq update && apt-get -y -qq install "$pkg"; }
	remove() { apt-get -y -qq purge shuttle; }
	;;
esac

install >/dev/null 2>&1 || fail "the package did not install"
cd /
shuttle version
shuttle help >/dev/null
grep -qx 'ExecStart=/usr/bin/shuttle daemon' "$unit" || fail "$unit does not start /usr/bin/shuttle"
grep -qx 'Exec=/usr/bin/shuttle open' "$desktop" || fail "$desktop does not run /usr/bin/shuttle"
grep -qx 'Icon=io.github.fqazzazee.Shuttle' "$desktop" || fail "$desktop does not name the app icon"
grep -qx 'Exec=/usr/bin/shuttle tray' "$autostart" || fail "$autostart does not start /usr/bin/shuttle tray"
grep -qx 'NotShowIn=GNOME;KDE;' "$autostart" ||
	fail "$autostart starts under GNOME or Plasma too, beside the extension or the plasmoid"
# The plasmoid as in the repo, with the extension's lib/ in it as ES modules.
grep -q '"Id": "io.github.fqazzazee.shuttle"' "$plasmoid/metadata.json" || fail "$plasmoid is not the plasmoid"
same /src/plasmoid/contents/ui/main.qml "$plasmoid/contents/ui/main.qml" || fail "$plasmoid's main.qml is not the repo's"
for f in /src/extension/lib/*.js; do
	[ -f "$plasmoid/contents/code/$(basename "$f" .js).mjs" ] || fail "$plasmoid lacks the extension's $(basename "$f")"
done
same /src/packaging/icons/io.github.fqazzazee.Shuttle.svg "$icon" || fail "$icon is not the repo's app icon"
same /src/extension/icons/shuttle-symbolic.svg "$symbolic" || fail "$symbolic is not the repo's symbolic icon"
# The extension as it is in the repo, folders and all, without its tests.
[ "$(sums /src/extension)" = "$(sums "$ext")" ] || fail "the installed extension is not the repo's: $(sums "$ext")"
[ -f /usr/share/licenses/shuttle/LICENSE ] || [ -f /usr/share/doc/shuttle/copyright ] || fail "no licence"
notices=
for f in /usr/share/licenses/shuttle/THIRD_PARTY_NOTICES /usr/share/doc/shuttle/copyright; do
	[ -f "$f" ] && notices=$f
done
[ -n "$notices" ] || fail "no third-party notices"
grep -q 'GNU LESSER GENERAL PUBLIC LICENSE' "$notices" && grep -q 'Version 3, 29 June 2007' "$notices" ||
	fail "the notices lack the LGPL-3.0 or GPL-3.0 text"
echo "installed: binary, user unit, desktop file, tray autostart, icons, extension, plasmoid, licence, notices"

remove >/dev/null 2>&1 || fail "the package did not remove"
for p in /usr/bin/shuttle "$unit" "$desktop" "$autostart" "$plasmoid" "$icon" "$symbolic" "$ext"; do
	[ ! -e "$p" ] || fail "$p is still there after removal"
done
echo "removed: nothing left behind"
