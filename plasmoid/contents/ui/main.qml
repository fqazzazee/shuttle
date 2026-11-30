// SPDX-License-Identifier: GPL-2.0-or-later

// shuttle in Plasma's system tray: what the GNOME extension's indicator is in
// GNOME's top bar. It asks the daemon how it is over D-Bus and shows the
// state as the extension does, from the extension's own lib/ (copied in as
// ES modules by `make plasmoid`).

pragma ComponentBehavior: Bound

import QtQuick
import org.kde.kirigami as Kirigami
import org.kde.plasma.components as PlasmaComponents
import org.kde.plasma.core as PlasmaCore
import org.kde.plasma.plasmoid
import org.kde.plasma.workspace.dbus as DBus

import "../code/daemon.mjs" as Daemon
import "../code/state.mjs" as State

PlasmoidItem {
    id: root

    // Whether the daemon answered last time, and the state it gave.
    property bool answered: false
    property string daemonState: ""
    readonly property string shown: answered && daemonState !== "" ? daemonState : State.NOT_RUNNING
    readonly property var look: State.presentation(shown)
    readonly property url busIcon: Qt.resolvedUrl("../icons/shuttle-symbolic.svg")

    function ask() {
        DBus.SessionBus.asyncCall({
            service: Daemon.SERVICE,
            path: Daemon.PATH,
            iface: "org.freedesktop.DBus.Properties",
            member: "GetAll",
            arguments: [new DBus.string(Daemon.INTERFACE)],
            signature: "(s)",
        }, reply => {
            root.daemonState = Daemon.unwrap(reply.value).State ?? "";
            root.answered = true;
        }, () => {
            root.answered = false;
        });
    }

    // For test/plasma; quiet unless debug logging is on.
    onShownChanged: console.debug("shuttle plasmoid:", shown)

    DBus.DBusServiceWatcher {
        id: watcher
        busType: DBus.BusType.Session
        watchedService: Daemon.SERVICE
        onRegisteredChanged: {
            if (registered)
                root.ask();
            else
                root.answered = false;
        }
    }
    Timer {
        interval: Daemon.EVERY
        repeat: true
        running: watcher.registered
        onTriggered: root.ask()
    }

    Plasmoid.status: PlasmaCore.Types.ActiveStatus
    toolTipMainText: "Shuttle"
    toolTipSubText: look.label

    compactRepresentation: MouseArea {
        onClicked: root.expanded = !root.expanded

        // The bus, always; it pulses while syncing, as in the extension.
        Kirigami.Icon {
            anchors.fill: parent
            source: root.busIcon
            isMask: true
            color: Kirigami.Theme.textColor

            SequentialAnimation on opacity {
                running: root.shown === "running"
                loops: Animation.Infinite
                alwaysRunToEnd: true
                NumberAnimation { to: 0.35; duration: 800; easing.type: Easing.InOutQuad }
                NumberAnimation { to: 1; duration: 800; easing.type: Easing.InOutQuad }
            }
        }
        // The state's own icon beside the bus, smaller; none while syncing.
        Kirigami.Icon {
            visible: root.look.icon !== State.SHUTTLE_ICON
            source: root.look.icon
            width: Math.round(parent.width * 0.55)
            height: width
            anchors.right: parent.right
            anchors.bottom: parent.bottom
        }
    }

    fullRepresentation: PlasmaComponents.Label {
        text: root.look.label
        padding: Kirigami.Units.largeSpacing
    }
}
