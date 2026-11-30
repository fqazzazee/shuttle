// SPDX-License-Identifier: GPL-2.0-or-later

// What the plasmoid needs of the daemon's D-Bus interface (internal/bus),
// and its replies made plain. Nothing here imports Plasma, so the unit tests
// run it in plain gjs, beside the extension's.

export const SERVICE = 'io.github.fqazzazee.Shuttle';
export const PATH = '/io/github/fqazzazee/Shuttle';
export const INTERFACE = 'io.github.fqazzazee.Shuttle1';

// EVERY is how often the plasmoid asks the daemon how it is, in ms. It asks
// rather than listens: Plasma 6.3, Debian stable's, cannot watch D-Bus
// signals from QML.
export const EVERY = 2000;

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
