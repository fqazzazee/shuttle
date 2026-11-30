// SPDX-License-Identifier: GPL-2.0-or-later

// shuttle in Plasma's system tray: what the GNOME extension's indicator is in
// GNOME's top bar. It asks the daemon how it is over D-Bus and shows the
// state, and in its popup every shuttle with what it is doing, with the
// extension's controls: pause and resume all, a switch and Sync now for each.
// What a state looks like and says comes from the extension's own lib/
// (copied in as ES modules by `make plasmoid`).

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

    // Whether the daemon answered last time; its state, and whether every
    // shuttle is paused.
    property bool answered: false
    property string daemonState: ""
    property bool allPaused: false
    readonly property string shown: answered && daemonState !== "" ? daemonState : State.NOT_RUNNING
    readonly property var look: State.presentation(shown)
    readonly property url busIcon: Qt.resolvedUrl("../icons/shuttle-symbolic.svg")
    // The shuttles: their names, each one's status from the daemon, and its
    // row as the extension's dropdown has it (lib/shuttles.js); and whether
    // the daemon has listed them yet. names changes only when the set of
    // shuttles does, so the popup's rows, and their switches, are not made
    // anew at every ask.
    property var names: []
    property var statuses: ({})
    property var rows: ({})
    property bool listed: false
    readonly property string message: !answered ? State.presentation(State.NOT_RUNNING).label
        : listed && names.length === 0 ? Daemon.NO_SHUTTLES : ""
    // Why the daemon refused the last request, until it takes one.
    property string complaint: ""
    // The D-Bus module's typed arguments, for daemon.mjs's messages.
    readonly property var types: ({
        string: v => new DBus.string(v),
        bool: v => new DBus.bool(v),
    })

    function ask() {
        DBus.SessionBus.asyncCall(Daemon.listShuttles(), reply => {
            const all = Daemon.unwrap(reply.value);
            const now = Date.now();
            const names = Object.keys(all).sort();
            if (names.join("\n") !== root.names.join("\n"))
                root.names = names;
            const rows = {};
            for (const name of names)
                rows[name] = Shuttles.row(name, all[name], now);
            root.statuses = all;
            root.rows = rows;
            root.listed = true;
        }, () => {
            root.listed = false;
        });
        DBus.SessionBus.asyncCall(Daemon.properties(root.types), reply => {
            const props = Daemon.unwrap(reply.value);
            root.daemonState = props.State ?? "";
            root.allPaused = props.Paused === true;
            root.answered = true;
        }, () => {
            root.answered = false;
        });
    }

    // request asks the daemon for what message asks: a refusal is said in
    // the popup, in the daemon's words (e.g. that the shuttle is turned off).
    // Either way the popup asks the daemon how things are now.
    function request(message, what) {
        DBus.SessionBus.asyncCall(message, () => {
            root.complaint = "";
            root.ask();
        }, e => {
            root.complaint = `Cannot ${what}: ${e?.message || "no answer"}`;
            root.ask();
        });
    }

    function open() {
        launcher.connectSource(Daemon.OPEN);
    }

    // What it shows, said for test/plasma in a category of its own that is
    // off unless turned on (QT_LOGGING_RULES): plain debug output reaches the
    // journal where a distribution leaves it on. The rows only when they
    // change, not at every ask.
    LoggingCategory {
        id: says
        name: "io.github.fqazzazee.shuttle"
        defaultLogLevel: LoggingCategory.Warning
    }
    property string saidRows: ""
    onShownChanged: console.debug(says, "shuttle plasmoid:", shown)
    onRowsChanged: {
        const now = names.map(n => `${n}=${rows[n]?.state}`).join(",");
        if (now !== saidRows) {
            saidRows = now;
            console.debug(says, "shuttle plasmoid rows:", now);
        }
    }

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

        RowLayout {
            Layout.fillWidth: true
            Kirigami.Heading {
                level: 4
                text: root.look.label
                Layout.fillWidth: true
            }
            // Pauses (off) and resumes (on) every shuttle, as the extension's
            // Quick Settings toggle does. A switch puts its binding back
            // after a toggle: the daemon's answer is what it shows.
            PlasmaComponents.Switch {
                visible: root.answered
                text: "All shuttles"
                checked: !root.allPaused
                onToggled: {
                    root.request(Daemon.setPaused(root.types, "", !checked), checked ? "resume" : "pause");
                    checked = Qt.binding(() => !root.allPaused);
                }
            }
        }
        PlasmaComponents.Label {
            visible: root.complaint !== ""
            text: root.complaint
            color: Kirigami.Theme.negativeTextColor
            wrapMode: Text.Wrap
            Layout.fillWidth: true
        }
        PlasmaComponents.Label {
            visible: root.message !== ""
            text: root.message
            wrapMode: Text.Wrap
            opacity: 0.7
            Layout.fillWidth: true
        }
        // A shuttle: its name and mode, when it last ran, Sync now and a
        // switch that pauses (off) and resumes (on) it; under them what it is
        // doing or what needs the user.
        Repeater {
            model: root.names
            delegate: ColumnLayout {
                id: shuttle
                required property string modelData
                readonly property var row: root.rows[modelData] ?? ({})
                readonly property var status: root.statuses[modelData] ?? ({})
                // A shuttle turned off in the config has nothing to pause or
                // sync: the TUI or the command line turns it back on.
                readonly property bool off: status.State === "disabled"
                spacing: 0
                Layout.fillWidth: true

                RowLayout {
                    Layout.fillWidth: true
                    Kirigami.Icon {
                        source: State.presentation(shuttle.row.state).icon === State.SHUTTLE_ICON
                            ? root.busIcon : State.presentation(shuttle.row.state).icon
                        isMask: source === root.busIcon
                        color: Kirigami.Theme.textColor
                        Layout.preferredWidth: Kirigami.Units.iconSizes.small
                        Layout.preferredHeight: Kirigami.Units.iconSizes.small
                    }
                    PlasmaComponents.Label {
                        text: shuttle.row.title ?? shuttle.modelData
                        elide: Text.ElideRight
                        Layout.fillWidth: true
                    }
                    PlasmaComponents.Label {
                        text: shuttle.row.when ?? ""
                        opacity: 0.7
                    }
                    // With every shuttle paused, one cannot be synced or
                    // resumed by itself: All shuttles resumes them.
                    PlasmaComponents.ToolButton {
                        visible: !shuttle.off
                        enabled: !root.allPaused
                        icon.name: "view-refresh-symbolic"
                        display: PlasmaComponents.AbstractButton.IconOnly
                        text: `Sync ${shuttle.modelData} now`
                        Accessible.name: text
                        PlasmaComponents.ToolTip.text: text
                        PlasmaComponents.ToolTip.visible: hovered
                        onClicked: root.request(Daemon.syncNow(root.types, shuttle.modelData), `sync ${shuttle.modelData}`)
                    }
                    PlasmaComponents.Switch {
                        enabled: !root.allPaused && !shuttle.off
                        checked: !shuttle.status.Paused
                        Accessible.name: `${shuttle.modelData}: on`
                        onToggled: {
                            const name = shuttle.modelData;
                            root.request(Daemon.setPaused(root.types, name, !checked), `${checked ? "resume" : "pause"} ${name}`);
                            checked = Qt.binding(() => !shuttle.status.Paused);
                        }
                    }
                }
                PlasmaComponents.Label {
                    readonly property string said: shuttle.off ? State.presentation("disabled").label : (shuttle.row.detail ?? "")
                    visible: said !== ""
                    text: said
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
