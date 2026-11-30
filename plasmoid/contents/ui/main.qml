// SPDX-License-Identifier: GPL-2.0-or-later

// shuttle in Plasma's system tray: what the GNOME extension's indicator is in
// GNOME's top bar. It asks the daemon how it is over D-Bus and shows the
// state, and in its popup every shuttle with what it is doing, as the
// extension does, from the extension's own lib/ (copied in as ES modules by
// `make plasmoid`).

pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.kde.plasma.components as PlasmaComponents
import org.kde.plasma.core as PlasmaCore
import org.kde.plasma.plasma5support as P5Support
import org.kde.plasma.plasmoid
import org.kde.plasma.workspace.dbus as DBus

import "../code/daemon.mjs" as Daemon
import "../code/shuttles.mjs" as Shuttles
import "../code/state.mjs" as State

PlasmoidItem {
    id: root

    // Whether the daemon answered last time, and the state it gave.
    property bool answered: false
    property string daemonState: ""
    readonly property string shown: answered && daemonState !== "" ? daemonState : State.NOT_RUNNING
    readonly property var look: State.presentation(shown)
    readonly property url busIcon: Qt.resolvedUrl("../icons/shuttle-symbolic.svg")
    // The shuttles as the extension's dropdown has them (lib/shuttles.js's
    // row), by name; and whether the daemon has listed them yet.
    property var rows: []
    property bool listed: false
    readonly property string message: !answered ? State.presentation(State.NOT_RUNNING).label
        : listed && rows.length === 0 ? Daemon.NO_SHUTTLES : ""

    function ask() {
        DBus.SessionBus.asyncCall({
            service: Daemon.SERVICE,
            path: Daemon.PATH,
            iface: Daemon.INTERFACE,
            member: "ListShuttles",
            arguments: [],
            signature: "",
        }, reply => {
            const all = Daemon.unwrap(reply.value);
            const now = Date.now();
            root.rows = Object.keys(all).sort().map(name => Shuttles.row(name, all[name], now));
            root.listed = true;
        }, () => {
            root.listed = false;
        });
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

    function open() {
        launcher.connectSource(Daemon.OPEN);
    }

    // For test/plasma; quiet unless debug logging is on.
    onShownChanged: console.debug("shuttle plasmoid:", shown)
    onRowsChanged: console.debug("shuttle plasmoid rows:", rows.map(r => `${r.name}=${r.state}`).join(","))

    P5Support.DataSource {
        id: launcher
        engine: "executable"
        onNewData: source => disconnectSource(source)
    }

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

    fullRepresentation: ColumnLayout {
        Layout.minimumWidth: Kirigami.Units.gridUnit * 18
        Layout.preferredWidth: Kirigami.Units.gridUnit * 22
        spacing: Kirigami.Units.smallSpacing

        Kirigami.Heading {
            level: 4
            text: root.look.label
            Layout.fillWidth: true
        }
        PlasmaComponents.Label {
            visible: root.message !== ""
            text: root.message
            wrapMode: Text.Wrap
            opacity: 0.7
            Layout.fillWidth: true
        }
        // A shuttle: its name and mode, when it last ran, and what it is
        // doing or what needs the user.
        Repeater {
            model: root.rows
            delegate: ColumnLayout {
                id: shuttle
                required property var modelData
                spacing: 0
                Layout.fillWidth: true

                RowLayout {
                    Layout.fillWidth: true
                    Kirigami.Icon {
                        source: State.presentation(shuttle.modelData.state).icon === State.SHUTTLE_ICON
                            ? root.busIcon : State.presentation(shuttle.modelData.state).icon
                        isMask: source === root.busIcon
                        color: Kirigami.Theme.textColor
                        Layout.preferredWidth: Kirigami.Units.iconSizes.small
                        Layout.preferredHeight: Kirigami.Units.iconSizes.small
                    }
                    PlasmaComponents.Label {
                        text: shuttle.modelData.title
                        elide: Text.ElideRight
                        Layout.fillWidth: true
                    }
                    PlasmaComponents.Label {
                        text: shuttle.modelData.when
                        opacity: 0.7
                    }
                }
                PlasmaComponents.Label {
                    visible: text !== ""
                    text: shuttle.modelData.detail
                    wrapMode: Text.Wrap
                    opacity: 0.7
                    font: Kirigami.Theme.smallFont
                    Layout.fillWidth: true
                    Layout.leftMargin: Kirigami.Units.iconSizes.small + Kirigami.Units.smallSpacing
                }
            }
        }
        PlasmaComponents.Button {
            text: "Open shuttle"
            icon.name: "utilities-terminal"
            onClicked: root.open()
            Layout.alignment: Qt.AlignRight
        }
    }
}
