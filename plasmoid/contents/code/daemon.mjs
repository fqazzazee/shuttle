// SPDX-License-Identifier: GPL-2.0-or-later

// What the plasmoid needs of the daemon's D-Bus interface (internal/bus),
// and its replies made plain. Nothing here imports Plasma, so the unit tests
// run it in plain gjs, beside the extension's.

export const SERVICE = 'io.github.fqazzazee.Shuttle';
export const PATH = '/io/github/fqazzazee/Shuttle';
export const INTERFACE = 'io.github.fqazzazee.Shuttle1';

// APP is the desktop file `make install` and the packages put in place,
// which runs `shuttle` in a terminal (packaging/desktop): Open shuttle
// launches it, as the extension does. OPEN is how, on Plasma: kstart
// (kde-cli-tools) launches it through KIO, which honours its Terminal=true.
export const APP = 'io.github.fqazzazee.Shuttle';
export const OPEN = `kstart --application ${APP}`;

// NO_SHUTTLES is said when the daemon runs with none: the extension's words.
export const NO_SHUTTLES = 'No shuttles yet: run shuttle in a terminal to add one';

// EVERY is how often the plasmoid asks the daemon how it is, in ms. It asks
// rather than listens: Plasma 6.3, Debian stable's, cannot watch D-Bus
// signals from QML.
export const EVERY = 2000;

// The messages for the daemon's methods, as SessionBus.asyncCall takes them.
// types makes the typed arguments (the D-Bus module's string and bool in
// QML; anything in the unit tests).
function call(member, args = [], signature = '') {
    return {service: SERVICE, path: PATH, iface: INTERFACE, member, arguments: args, signature};
}

export function listShuttles() {
    return call('ListShuttles');
}

// properties gets the daemon's properties: State, Paused, the rates.
export function properties(types) {
    const m = call('GetAll', [types.string(INTERFACE)], '(s)');
    m.iface = 'org.freedesktop.DBus.Properties';
    return m;
}

export function syncNow(types, name) {
    return call('SyncNow', [types.string(name)], '(s)');
}

// setPaused pauses or resumes the named shuttle, or every shuttle for "".
export function setPaused(types, name, paused) {
    return call('SetPaused', [types.string(name), types.bool(paused)], '(sb)');
}

// unwrap is a reply from org.kde.plasma.workspace.dbus as plain values, as
// GJS's recursiveUnpack gives the extension: that module wraps strings and
// numbers as {value}, leaves booleans bare, and gives arrays as array-likes
// that are not Arrays.
export function unwrap(v) {
    if (Array.isArray(v) || (v && typeof v === 'object' && typeof v.length === 'number'))
        return Array.from(v, unwrap);
    if (v && typeof v === 'object') {
        const keys = Object.keys(v);
        if (keys.length === 1 && keys[0] === 'value')
            return unwrap(v.value);
        // A loop, not Object.fromEntries: QML's JavaScript engine (Qt 6.11)
        // throws a bare "Type error" on it where gjs does not.
        const out = {};
        for (const k of keys)
            out[k] = unwrap(v[k]);
        return out;
    }
    return v;
}
