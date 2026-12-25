// Tests of ../js/theme.js: node --test theme_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const css = fs.readFileSync(path.join(__dirname, '../css/gostfix.css'), 'utf8').replace(/\/\*[^]*?\*\//g, '');

// rules is enough of a parser for the blocks of the themes.
function rules(text) {
    return Array.from(text.matchAll(/([^{}]+)\{([^{}]*)\}/g), ([, selector, body]) => ({
        selectorText: selector.trim(),
        style: {getPropertyValue: name => (new RegExp(name + ':([^;]*);').exec(body) || ['', ''])[1]},
    }));
}

function load(stored, darkSystem, forbidden, styles) {
    const store = {theme: stored};
    const access = callback => { if (forbidden) throw new Error('forbidden'); return callback(); };
    const context = vm.createContext({
        document: {documentElement: {dataset: {}}, styleSheets: [{cssRules: rules(styles || css)}]},
        window: {matchMedia: () => ({matches: darkSystem})},
        localStorage: {
            getItem: name => access(() => store[name] ?? null),
            setItem: (name, value) => access(() => { store[name] = value; }),
        },
    });
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/theme.js'), 'utf8') + ';this.themes = themes;', context);
    return {js: context, store: store, shown: () => context.document.documentElement.dataset.theme};
}

test('the choice counts, otherwise the system', () => {
    for (const [stored, dark, want] of [
        [undefined, false, 'light'], [undefined, true, 'dark'], ['light', true, 'light'],
        ['dark', false, 'dark'], ['removed', false, 'light'], ['toString', false, 'light'],
    ]) {
        assert.strictEqual(load(stored, dark).shown(), want, stored + ' ' + dark);
    }
});

test('a choice is shown and stored', () => {
    const page = load(undefined, false);
    page.js.setTheme('dark');
    assert.strictEqual(page.shown(), 'dark');
    assert.strictEqual(page.store.theme, 'dark');
});

test('it works without storage', () => {
    const page = load(undefined, false, true);
    assert.strictEqual(page.shown(), 'light');
    page.js.setTheme('dark');
    assert.strictEqual(page.shown(), 'dark');
});

test('a block in the styles is all that a theme needs', () => {
    assert.deepStrictEqual({...load().js.themes}, {light: 'Light', dark: 'Dark'});
    const page = load('ocean', false, false, css + '[data-theme="ocean"] { --name: "Deep Ocean"; } [data-theme=draft] { --radius: 0; }');
    assert.deepStrictEqual({...page.js.themes}, {light: 'Light', dark: 'Dark', ocean: 'Deep Ocean'});
    assert.strictEqual(page.shown(), 'ocean');
});

test('only the themes have colors, and every value exists', () => {
    const source = fs.readFileSync(path.join(__dirname, '../css/gostfix.css'), 'utf8');
    const [themes, rest] = source.split('/* ==== 2.');
    assert.doesNotMatch(rest, /#[0-9a-f]{3,8}\b|rgba?\(/i);
    for (const [, name] of rest.matchAll(/var\((--[\w-]+)\)/g)) {
        assert.ok(name == '--icon' || themes.includes('    ' + name + ': '), name);
    }
});
