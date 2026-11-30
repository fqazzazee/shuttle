#!/usr/bin/env bash
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0
#
# shuttle's tray icon and plasmoid in a headless KDE Plasma 6, in a throwaway
# container: each shows in Plasma's own tray and follows a running daemon. Nothing of
# the host's session, bus or config is used. No screenshot: KWin 6.8 crashes
# taking one with its virtual output.
set -euo pipefail

podman=${PODMAN:-podman}
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin" "$tmp/out"
(cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$tmp/bin/shuttle" ./cmd/shuttle && make -s plasmoid)
cp -r "$root/build/plasmoid" "$tmp/bin/plasmoid"
cp "$here/inside.sh" "$here/controls.qml" "$tmp/bin/"
chmod -R a+rX "$tmp"

$podman build -q -t shuttle-test-plasma -f "$here/Containerfile" "$here" >/dev/null
$podman run --rm -v "$tmp/bin:/opt/shuttle:ro,z" -v "$tmp/out:/out:z" shuttle-test-plasma \
	dbus-run-session -- bash /opt/shuttle/inside.sh 2>"$tmp/out/session.log" || {
	# KWin, plasmashell and the daemon write at length: shown only when
	# something went wrong.
	for f in "$tmp"/out/*.log; do echo "--- $(basename "$f")"; tail -20 "$f"; done
	exit 1
}
