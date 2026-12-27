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

// Tests of ../js/settings.js: node --test settings_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

function load() {
    const requests = [];
    const toasts = [];
    const elements = {};
    const state = {statusLineCalls: 0};
    const context = {
        window: {location: {hash: ''}},
        Severity: {Normal: 1, Warning: 2, Critical: 3},
        showToast(severity, message) {
            toasts.push({severity, message});
        },
        addValidation() {},
        validateForm() {},
        validatePassword() {},
        validateFullName() {},
        lastMailbox: () => '0',
        loadStatusLine() {
            state.statusLineCalls += 1;
        },
        api: {
            failure: error => error,
            settings: {
                updateAccount(request) {
                    return new Promise((resolve, reject) => {
                        requests.push({request: {...request}, resolve, reject});
                    });
                }
            }
        }
    };
    const element = () => {
        const handlers = {};
        return {handlers, on(name, ...rest) { handlers[name] = rest.at(-1); return this; }};
    };
    const windowElement = element();
    context.$ = selector => {
        if (selector === context.window) {
            return windowElement;
        }
        if (typeof selector === 'string') {
            return elements[selector] = elements[selector] || element();
        }
        return selector;
    };
    vm.createContext(context);
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/settings.js'), 'utf8'), context);
    context.showSettingsPage = () => {};
    context.initSettings();
    return {requests, toasts, handlers: elements['#passwordForm'].handlers, state};
}

function submitPasswordForm(handlers) {
    const triggered = [];
    const form = {
        password: 'new-secret-1',
        oldPassword: 'old-secret-1',
        find(selector) {
            if (selector === '[name=password]') {
                return {val: () => form.password};
            }
            if (selector === '[name=oldPassword]') {
                return {val: () => form.oldPassword};
            }
            if (selector === '[name=fullName]') {
                return {val: () => form.fullName};
            }
            if (selector === 'input[type=password], .password input') {
                return {
                    val(value) {
                        form.password = value;
                        form.oldPassword = value;
                        return this;
                    },
                    trigger(name) {
                        triggered.push(name);
                        return this;
                    }
                };
            }
            throw new Error('Unexpected selector: ' + selector);
        }
    };
    let prevented = false;
    handlers.submit.call(form, {preventDefault: () => { prevented = true; }});
    return {form, prevented, triggered};
}

test('a password is changed', async () => {
    const {requests, toasts, handlers, state} = load();
    const {form, prevented, triggered} = submitPasswordForm(handlers);
    assert.strictEqual(prevented, true);
    assert.strictEqual(requests.length, 1);
    assert.deepStrictEqual(requests[0].request, {
        oldPassword: 'old-secret-1', password: 'new-secret-1', fullName: ''
    });
    assert.deepStrictEqual(toasts, []);
    requests[0].resolve({});
    await new Promise(resolve => setImmediate(resolve));
    assert.deepStrictEqual(toasts, [
        {severity: 1, message: 'Your password was changed'}
    ]);
    assert.strictEqual(form.password, '');
    assert.strictEqual(form.oldPassword, '');
    assert.deepStrictEqual(triggered, ['input'], 'the button is disabled again');
    assert.strictEqual(state.statusLineCalls, 1);
});

test('the current password is wrong', async () => {
    const {requests, toasts, handlers, state} = load();
    const {form} = submitPasswordForm(handlers);
    requests[0].reject({code: 'PERMISSION_DENIED', reason: 'WRONG_PASSWORD', text: 'x'});
    await new Promise(resolve => setImmediate(resolve));
    assert.deepStrictEqual(toasts, [
        {severity: 2, message: 'Unable to change your password: the current password is wrong'}
    ]);
    assert.strictEqual(form.password, 'new-secret-1');
    assert.strictEqual(form.oldPassword, 'old-secret-1');
    assert.strictEqual(state.statusLineCalls, 0);
});

test('a password is not changed for another reason', async () => {
    const {requests, toasts, handlers} = load();
    submitPasswordForm(handlers);
    requests[0].reject({code: 'UNAVAILABLE', reason: '', text: 'no answer'});
    await new Promise(resolve => setImmediate(resolve));
    assert.deepStrictEqual(toasts, [
        {severity: 2, message: 'Unable to change your password: no answer'}
    ]);
});
