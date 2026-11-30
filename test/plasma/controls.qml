// SPDX-License-Identifier: GPL-2.0-or-later

// Sends one of the plasmoid's requests to the daemon, made as the plasmoid
// makes it (daemon.mjs's messages, the D-Bus module's typed arguments, as in
// main.qml), through Plasma's own D-Bus module: a click on a control, where
// nothing can click. Run by inside.sh:
//
//     qml controls.qml -- setPaused <name> <true|false>
//     qml controls.qml -- syncNow <name>
//
// It exits 0 when the daemon takes the request, 1 when it refuses it.

import QtQuick
import org.kde.plasma.workspace.dbus as DBus

import "plasmoid/contents/code/daemon.mjs" as Daemon

Item {
    readonly property var types: ({
        string: v => new DBus.string(v),
        bool: v => new DBus.bool(v),
    })

    Component.onCompleted: {
        const args = Qt.application.arguments;
        const [call, name, flag] = args.slice(args.indexOf("--") + 1);
        const message = call === "setPaused" ? Daemon.setPaused(types, name, flag === "true")
            : Daemon.syncNow(types, name);
        DBus.SessionBus.asyncCall(message, () => Qt.exit(0), e => {
            console.warn(`${call} ${name}: ${e?.message}`);
            Qt.exit(1);
        });
    }
}
