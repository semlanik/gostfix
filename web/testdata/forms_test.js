/*
 * MIT License
 *
 * Copyright (c) 2020 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

// Tests of ../js/forms.js: node --test forms_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const context = vm.createContext({});
vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/forms.js'), 'utf8') + ';this.passwordRegex = passwordRegex;', context);

test('every digit makes a password strong', () => {
    for (let digit = 0; digit < 10; digit++) {
        assert.ok(context.passwordRegex.test('password' + digit), 'digit ' + digit);
    }
    assert.ok(!context.passwordRegex.test('password'));
});

// A name is only good if the server says so, and only for the name that is there now.
test('a taken name and a late answer', async () => {
    const requests = [], timers = [], toasts = [];
    const field = {value: '', classes: new Set()};
    const button = {disabled: true};
    const div = {addClass: name => field.classes.add(name), removeClass: name => field.classes.delete(name)};
    const input = {val: () => field.value, parent: () => div};
    const form = {find: name => name == '.field' ? {hasClass: value => field.classes.has(value)} : {prop: (property, value) => { button[property] = value; }}};
    const page = vm.createContext({
        $: selector => selector == '#form' ? form : input,
        setTimeout: callback => timers.push(callback),
        clearTimeout: id => { timers[id - 1] = () => {}; },
        Severity: {Critical: 3},
        showToast: (severity, message) => toasts.push({severity: severity, message: message}),
        api: {failure: error => error, registration: {checkName: request => new Promise((resolve, reject) => requests.push({...request, resolve: resolve, reject: reject}))}},
    });
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/forms.js'), 'utf8'), page);
    const type = value => { field.value = value; page.validateEmail('#user', '#form'); timers.at(-1)(); };
    const settle = () => new Promise(resolve => setImmediate(resolve));

    type('alice');
    assert.strictEqual(requests[0].name, 'alice');
    assert.ok(field.classes.has('bad') && button.disabled, 'nobody has checked it yet');
    requests[0].resolve({available: false});
    await settle();
    assert.ok(field.classes.has('bad') && button.disabled);

    type('carol');
    type('alice');
    requests[1].resolve({available: true});
    await settle();
    assert.ok(field.classes.has('bad') && button.disabled, 'the answer is for carol');
    requests[2].reject({code: 'UNAVAILABLE', text: 'no answer'});
    await settle();
    assert.ok(field.classes.has('bad') && button.disabled);
    assert.deepStrictEqual(toasts, [{severity: 3, message: 'Unable to check the name: no answer'}]);

    type('erin');
    type('frank');
    requests[3].reject({code: 'UNAVAILABLE', text: 'too late'});
    await settle();
    assert.strictEqual(toasts.length, 1);

    type('dave');
    requests[5].resolve({available: true});
    await settle();
    assert.ok(!field.classes.has('bad') && !button.disabled);

    type('gina');
    type('gina');
    requests[7].resolve({available: true});
    await settle();
    requests[6].reject({code: 'UNAVAILABLE', text: 'too late'});
    await settle();
    assert.strictEqual(toasts.length, 1);
    assert.ok(!field.classes.has('bad'));

    type('alice');
    type('alice');
    requests[9].resolve({available: false});
    await settle();
    requests[8].reject({code: 'UNAVAILABLE', text: 'too late'});
    await settle();
    assert.strictEqual(toasts.length, 1, 'the newer answer counts');
});
