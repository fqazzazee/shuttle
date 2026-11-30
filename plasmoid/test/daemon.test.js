// SPDX-License-Identifier: GPL-2.0-or-later

import {APP, INTERFACE, OPEN, PATH, SERVICE, unwrap} from '../contents/code/daemon.mjs';
import {equal, ok, readRepoFile, test} from '../../extension/test/t.js';

// The names the plasmoid calls are the daemon's: this reads them from it.
test('the bus names are the daemon\'s', () => {
    const go = readRepoFile('internal/bus/server.go');
    ok(go.includes(`Name      = "${SERVICE}"`), `server.go has no Name "${SERVICE}"`);
    ok(go.includes(`dbus.ObjectPath("${PATH}")`), `server.go has no Path "${PATH}"`);
    ok(go.includes(`Interface = "${INTERFACE}"`), `server.go has no Interface "${INTERFACE}"`);
});

// A GetAll reply, as the D-Bus module hands it to QML in Plasma 6.8.
test('a reply comes out as recursiveUnpack gives it', () => {
    const arrayLike = {length: 1, 0: {Path: {value: 'a.txt'}, Reason: {value: 'both changed'}}};
    const got = unwrap({State: {value: 'idle'}, Paused: false, Done: {value: 3}, Conflicts: arrayLike, Errors: {length: 0}});
    equal(JSON.stringify(got),
        JSON.stringify({State: 'idle', Paused: false, Done: 3, Conflicts: [{Path: 'a.txt', Reason: 'both changed'}], Errors: []}));
    ok(Array.isArray(got.Conflicts), 'Conflicts is not an Array: the extension\'s helpers call .filter on it');
});

test('plain values pass through', () => {
    for (const v of ['x', 0, true, null, undefined])
        equal(unwrap(v), v);
});

// Open shuttle launches the desktop file the packages and `make install`
// put in place, by its name there.
test('Open shuttle launches the installed desktop file', () => {
    const make = readRepoFile('Makefile');
    ok(make.includes(`DESKTOP     := ${APP}.desktop`), `the Makefile installs no ${APP}.desktop`);
    readRepoFile(`packaging/desktop/${APP}.desktop.in`);
    equal(OPEN, `kstart --application ${APP}`);
});
