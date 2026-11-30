// SPDX-License-Identifier: GPL-2.0-or-later

// Lint for the GNOME extension and the plasmoid's JavaScript (`make lint-extension`): correctness, and the
// few rules the code is already written to. Formatting rules have left
// eslint's core; none are checked.

import js from '@eslint/js';

// What gjs and GNOME Shell provide besides the language. global is the
// Shell's; the unit tests run in plain gjs, which has the rest, and ARGV
// for a script's arguments.
const gjs = {
    ARGV: 'readonly',
    console: 'readonly',
    global: 'readonly',
    log: 'readonly',
    logError: 'readonly',
    print: 'readonly',
    printerr: 'readonly',
    TextDecoder: 'readonly',
    TextEncoder: 'readonly',
};

export default [
    js.configs.recommended,
    {
        files: ['extension/**/*.js', 'test/extension/**/*.js', 'plasmoid/**/*.js', 'plasmoid/**/*.mjs'],
        languageOptions: {
            ecmaVersion: 2024,
            sourceType: 'module',
            globals: gjs,
        },
        rules: {
            // GNOME's style: braces only where a body takes more than a line.
            'curly': ['error', 'multi-or-nest', 'consistent'],
            'eqeqeq': 'error',
            'no-unused-vars': ['error', {argsIgnorePattern: '^_'}],
            'no-var': 'error',
            'prefer-const': 'error',
        },
    },
    // The plasmoid's code runs in QML's JavaScript engine too, which lacks
    // some of what gjs takes: what has bitten is kept out here. Its own
    // code, and the extension's lib/, which it imports.
    {
        files: ['plasmoid/**/*.mjs', 'extension/lib/**/*.js'],
        rules: {
            'no-restricted-properties': ['error', {
                object: 'Object', property: 'fromEntries',
                message: 'QML\'s engine (Qt 6.11) throws "Type error" on it: build the object in a loop.',
            }],
            'no-restricted-syntax': ['error', {
                selector: 'ObjectExpression > SpreadElement',
                message: 'QML\'s engine (Qt 6.11) cannot parse object spread: set the properties one by one.',
            }],
        },
    },
];
