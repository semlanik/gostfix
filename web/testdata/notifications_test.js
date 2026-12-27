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

// Tests of ../js/notifications.js: node --test notifications_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

function load() {
    const classes = new Set(['toast', 'hidden']);
    const html = [];
    const timers = [];
    let text = '';
    const toast = {
        length: 0,
        text(value) {
            text = value;
            return toast;
        },
        addClass(name) {
            name.split(' ').forEach(value => classes.add(value));
            return toast;
        },
        removeClass(name) {
            name.split(' ').forEach(value => classes.delete(value));
            return toast;
        }
    };
    const context = vm.createContext({
        $(selector) {
            if (selector === 'body') {
                return {
                    append(value) {
                        html.push(value);
                        toast.length = 1;
                    }
                };
            }
            if (selector === '#toast') {
                return toast;
            }
            throw new Error('unexpected selector: ' + selector);
        },
        setTimeout(callback, time) {
            timers.push({callback, time, cancelled: false});
            return timers.length;
        },
        clearTimeout(id) {
            if (id === undefined || id === null || id === 0) {
                return;
            }
            const timer = timers[id - 1];
            if (timer) {
                timer.cancelled = true;
            }
        }
    });
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/notifications.js'), 'utf8') + ';this.Severity = Severity;', context);
    return {
        context,
        classes,
        get text() {
            return text;
        },
        html,
        timers
    };
}

function runTimer(timer) {
    if (!timer.cancelled) {
        timer.callback();
    }
}

test('each severity shows the text and only its own class', () => {
    const env = load();
    const cases = [
        [env.context.Severity.Normal, 'normal'],
        [env.context.Severity.Warning, 'warning'],
        [env.context.Severity.Critical, 'critical']
    ];
    for (const [severity, name] of cases) {
        env.context.showToast(severity, 'text of ' + name);
        assert.strictEqual(env.text, 'text of ' + name);
        assert.ok(env.classes.has(name));
        for (const other of ['normal', 'warning', 'critical']) {
            if (other !== name) {
                assert.ok(!env.classes.has(other));
            }
        }
        assert.ok(!env.classes.has('hidden'));
    }
});

test('the timer delay depends on severity and hides the toast', () => {
    const env = load();
    env.context.showToast(env.context.Severity.Normal, 'normal');
    env.context.showToast(env.context.Severity.Warning, 'warning');
    env.context.showToast(env.context.Severity.Critical, 'critical');
    assert.deepStrictEqual(env.timers.map(timer => timer.time), [2000, 5000, 5000]);
    for (const timer of env.timers) {
        runTimer(timer);
    }
    assert.ok(env.classes.has('hidden'));
});

test('a second toast replaces the first and cancels its timer', () => {
    const env = load();
    env.context.showToast(env.context.Severity.Normal, 'first');
    const firstTimer = env.timers[0];
    env.context.showToast(env.context.Severity.Critical, 'second');
    assert.strictEqual(env.text, 'second');
    assert.strictEqual(env.html.length, 1);
    assert.ok(env.html[0].includes('role="alert"'), 'toast html has an alert role');
    assert.ok(!env.classes.has('normal'));
    assert.ok(env.classes.has('critical'));
    assert.ok(firstTimer.cancelled);
    runTimer(firstTimer);
    assert.ok(!env.classes.has('hidden'));
    runTimer(env.timers[1]);
    assert.ok(env.classes.has('hidden'));
});
