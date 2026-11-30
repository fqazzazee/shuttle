// SPDX-License-Identifier: GPL-2.0-or-later

import {APP, INTERFACE, OPEN, PATH, SERVICE, listShuttles, properties, setPaused, syncNow, unwrap} from '../contents/code/daemon.mjs';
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

// The calls the popup makes are methods the daemon has, with its argument
// types: internal/bus exports its server's methods as they are in Go.
test('every call is one of the daemon\'s methods, typed as there', () => {
    const go = readRepoFile('internal/bus/server.go');
    const dbusType = {string: 's', bool: 'b'};
    const types = {string: v => ({s: v}), bool: v => ({b: v})};
    const calls = [listShuttles(), syncNow(types, 'docs'), setPaused(types, 'docs', true), setPaused(types, '', false)];
    for (const c of calls) {
        equal(c.service, SERVICE, `${c.member}: service`);
        equal(c.path, PATH, `${c.member}: path`);
        equal(c.iface, INTERFACE, `${c.member}: interface`);
        const m = go.match(new RegExp(`^func \\(s \\*server\\) ${c.member}\\(([^)]*)\\)`, 'm'));
        ok(m, `server.go has no method ${c.member}`);
        const want = m[1].split(',').filter(Boolean).map(p => dbusType[p.trim().split(/\s+/)[1]]).join('');
        equal(c.signature, want ? `(${want})` : '', `${c.member}: signature`);
        equal(c.arguments.map(a => Object.keys(a)[0]).join(''), want, `${c.member}: argument types`);
    }
    equal(JSON.stringify(setPaused(types, 'docs', true).arguments), JSON.stringify([{s: 'docs'}, {b: true}]));
});

test('the properties come from the Properties interface, for the daemon\'s', () => {
    const p = properties({string: v => ({s: v})});
    equal(p.iface, 'org.freedesktop.DBus.Properties');
    equal(p.member, 'GetAll');
    equal(JSON.stringify(p.arguments), JSON.stringify([{s: INTERFACE}]));
});
