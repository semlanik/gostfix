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


// Tests of ../js/index.js with a small fake of jQuery: node --test index_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const row = id => '<div id="mail' + id + '"></div>';

// load runs index.js. Requests wait in page.requests until they are answered.
function load(hash) {
    const elements = {};
    let rows = [];
    const inserted = [];
    const element = function(selector) {
        const mail = /^#mail([0-9a-f]+)$/.exec(selector);
        const state = elements[selector] = (selector[0] != '<' && elements[selector]) || {text: '', html: '', prop: {}, css: {}, attr: {}, classes: {}, events: {}, children: []};
        const self = {
            length: mail && !rows.includes(mail[1]) ? 0 : 1,
            text: value => { state.text = value; return self; },
            html: value => {
                if (value === undefined) {
                    return state.html;
                }
                state.html = value;
                if (selector == '#mailList') {
                    rows = Array.from(value.matchAll(/id="mail([0-9a-f]+)"/g), match => match[1]);
                    // The checkboxes are part of the list, new ones aren't checked.
                    Object.keys(elements).filter(name => name.startsWith('#mailCheckbox')).forEach(name => delete elements[name]);
                }
                return self;
            },
            prop: (name, value) => {
                if (value === undefined) {
                    return state.prop[name];
                }
                state.prop[name] = value;
                return self;
            },
            css: (name, value) => { state.css[name] = value; return self; },
            attr: (name, value) => {
                if (value === undefined) {
                    return state.attr[name];
                }
                state.attr[name] = value;
                return self;
            },
            addClass: name => { state.classes[name] = true; return self; },
            removeClass: name => { delete state.classes[name]; return self; },
            remove: () => { rows = rows.filter(id => !mail || id != mail[1]); return self; },
            append: child => { state.children.push(child); return self; },
            insertBefore: () => { inserted.push(state); return self; },
            each: callback => {
                rows.forEach(id => callback.call({id: 'mailCheckbox' + id}));
                return self;
            },
            hasClass: name => state.classes[name] === true,
        };
        self.on = (name, callback) => { state.events[name] = callback; return self; };
        self.state = state;
        self.ready = callback => { ready = callback; return self; };
        for (const name of ['show', 'hide', 'val']) {
            self[name] = () => self;
        }
        return self;
    };
    const $ = selector => element(typeof selector == 'string' ? selector : 'object');
    let ready = null;
    const settings = [];
    $.ajaxSetup = value => { settings.push(value); };
    const requests = [];
    const toasts = [];
    $.ajax = request => { requests.push(request); };
    const location = {hash: hash || ''};
    const replaced = [];
    const context = vm.createContext({
        $: $,
        document: {},
        window: {location: location},
        history: {replaceState: (state, title, url) => { replaced.push(url); location.hash = url; }},
        console: {log: () => {}},
        Severity: {Critical: 2},
        showToast: (severity, message) => { toasts.push({severity: severity, message: message}); },
        URLSearchParams: URLSearchParams,
    });
    context.window.history = context.history;
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/index.js'), 'utf8'), context);
    context.mailbox = '0';
    // Not under test, they need more of a browser.
    context.setDetailsVisible = () => {};
    context.setMailNewVisible = () => {};
    return {
        js: context,
        requests: requests,
        location: location,
        replaced: replaced,
        rows: () => rows,
        toasts: toasts,
        inserted: inserted,
        ready: () => ready(),
        events: selector => Object.keys(element(selector).state.events),
        attr: (selector, name) => element(selector).attr(name),
        text: selector => elements[selector].text,
        html: selector => element(selector).html(),
        addClass: (selector, name) => element(selector).addClass(name),
        hasClass: (selector, name) => element(selector).hasClass(name),
        checked: id => element('#mailCheckbox' + id).prop('checked') === true,
        pager: () => elements['#currentPageIndex'].text + '/' + elements['#totalPageCount'].text,
        // answer takes the oldest request, which has to be for this list.
        answer: (folder, page, total, ids) => {
            const request = requests.shift();
            assert.ok(request, 'no request');
            assert.strictEqual(request.url, '/m/0/mailList');
            assert.deepStrictEqual({...request.data}, {folder: folder, page: page});
            request.success(JSON.stringify({total: total, html: ids.map(row).join('')}));
        },
        // take takes the oldest requests, which have to be for single mails.
        take: (type, ids) => {
            const taken = requests.splice(0, ids.length);
            assert.deepStrictEqual(taken.map(request => request.type + ' ' + request.url), ids.map(id => type + ' /mail/' + id));
            return taken;
        },
    };
}

function open(folder, page, total, ids) {
    const loaded = load('#' + folder + page);
    loaded.js.updateMailList(folder, page);
    loaded.answer(folder, page, total, ids);
    return loaded;
}

// The fake has no function that jQuery 4 removed.
test('page starts with jQuery 4', () => {
    const page = load('#Inbox0');
    page.location.pathname = '/m/2';
    const stored = {};
    page.js.sessionStorage = {setItem: (name, value) => { stored[name] = value; }};
    let connected = 0;
    page.js.connectNotifier = () => { connected++; };
    let status = '';
    page.js.loadStatusLine = mailbox => { status = mailbox; }; // of account.js
    page.ready();
    assert.strictEqual(status, '2');
    assert.strictEqual(page.js.mailbox, '2');
    assert.deepStrictEqual(stored, {mailbox: '2'});
    assert.ok(page.events('object').includes('hashchange'));
    assert.deepStrictEqual(page.events('#mailNewButton'), ['click']);
    assert.deepStrictEqual(page.events('#toEmailField'), ['input', 'keydown']);
    assert.strictEqual(connected, 1);
    const urls = page.requests.map(request => request.url);
    for (const url of ['/m/2/mailList', '/m/2/folders']) {
        assert.ok(urls.includes(url), url + ' in ' + urls);
    }
});

test('number of pages', () => {
    for (const [total, pages] of [[0, 1], [1, 1], [49, 1], [50, 1], [51, 2], [100, 2], [101, 3]]) {
        assert.strictEqual(open('Inbox', 0, total, ['a1']).pager(), '1/' + pages, total + ' mails');
    }
});

test('removing all mails of a page loads the next ones once', () => {
    const page = open('Trash', 0, 120, ['a1', 'a2', 'a3']);
    ['a1', 'a2', 'a3'].forEach(page.js.addToSelectionList);
    page.js.removeSelection();
    const [first, second, third] = page.take('DELETE', ['a1', 'a2', 'a3']);
    first.success();
    third.success();
    assert.deepStrictEqual(page.rows(), ['a2']);
    assert.strictEqual(page.requests.length, 0, 'loaded too early');
    second.success();
    page.answer('Trash', 0, 70, ['b1', 'b2']);
    assert.strictEqual(page.requests.length, 0);
    assert.deepStrictEqual(page.rows(), ['b1', 'b2']);
    assert.strictEqual(page.pager(), '1/2');
    assert.ok(!page.checked('b1'));
});

test('removing one mail keeps the page and the selection', () => {
    const page = open('Inbox', 1, 120, ['a1', 'a2', 'a3']);
    page.js.addToSelectionList('a1');
    page.js.addToSelectionList('a2');
    let removed = '';
    page.js.removeMail('a3', id => { removed = id; });
    const [request] = page.take('PATCH', ['a3']);
    assert.deepStrictEqual({...request.data}, {trash: 'true'});
    request.success();
    assert.strictEqual(removed, 'a3');
    page.answer('Inbox', 1, 119, ['a1', 'b1']); // a2 was removed elsewhere
    assert.deepStrictEqual(Array.from(page.js.selectionList), ['a1']);
    assert.ok(page.checked('a1'));
    assert.strictEqual(page.pager(), '2/3');
    page.js.updateMailList('Inbox', 1);
    page.answer('Inbox', 1, 119, ['a1', 'b1']);
    assert.strictEqual(page.js.selectionList.length, 0, 'only a refresh keeps the selection');
    assert.ok(!page.checked('a1'));
});

test('restoring loads the list', () => {
    const page = open('Trash', 0, 51, ['a1', 'a2']);
    page.js.addToSelectionList('a1');
    page.js.addToSelectionList('a2');
    page.js.restoreSelection();
    const [first, second] = page.take('PATCH', ['a1', 'a2']);
    first.success();
    assert.strictEqual(page.requests.length, 0, 'loaded too early');
    second.success();
    page.answer('Trash', 0, 49, ['b1']);
    assert.strictEqual(page.requests.length, 0);
    assert.deepStrictEqual(page.rows(), ['b1']);
    assert.strictEqual(page.pager(), '1/1');
});

test('the last page is gone', () => {
    const page = open('Trash', 2, 101, ['a1']);
    page.location.hash = '#Trash2/a1';
    page.js.removeMail('a1');
    page.take('DELETE', ['a1'])[0].success();
    page.answer('Trash', 2, 100, []);
    assert.strictEqual(page.location.hash, '#Trash1/a1');
    assert.deepStrictEqual(page.replaced, ['#Trash1/a1'], 'Back would lead to the missing page');
    page.answer('Trash', 1, 100, ['b1']);
    assert.strictEqual(page.requests.length, 0);
    assert.strictEqual(page.pager(), '2/2');
    page.js.nextPage();
    assert.strictEqual(page.location.hash, 'Trash1');
});

test('the folder is empty', () => {
    const page = open('Trash', 0, 1, ['a1']);
    page.js.removeMail('a1');
    page.take('DELETE', ['a1'])[0].success();
    page.answer('Trash', 0, 0, []);
    assert.strictEqual(page.requests.length, 0);
    assert.strictEqual(page.pager(), '1/1');
});

test('failed removals', () => {
    const page = open('Trash', 0, 2, ['a1', 'a2']);
    page.js.removeMail('a1');
    page.take('DELETE', ['a1'])[0].error({}, 'error', 'failed');
    assert.strictEqual(page.requests.length, 0, 'nothing was removed');
    page.js.removeMail('a1');
    page.js.removeMail('a2');
    const [first, second] = page.take('DELETE', ['a1', 'a2']);
    first.success();
    second.error({}, 'error', 'failed');
    page.answer('Trash', 0, 1, ['a2']);
    assert.deepStrictEqual(page.rows(), ['a2']);
    page.js.restoreMail('a2');
    page.take('PATCH', ['a2'])[0].error({}, 'error', 'failed');
    assert.strictEqual(page.requests.length, 0, 'nothing was restored');
    page.js.restoreMail('a2');
    page.take('PATCH', ['a2'])[0].success();
    page.answer('Trash', 0, 0, []);
});

test('going to another folder and back at once', () => {
    const page = open('Inbox', 0, 1, ['a1']);
    page.location.hash = '#Trash';
    page.js.onHashChanged();
    const late = page.requests.shift();
    page.location.hash = '#Inbox';
    page.js.onHashChanged();
    late.success(JSON.stringify({total: 1, html: row('b1')}));
    assert.deepStrictEqual(page.rows(), ['a1']);
    page.answer('Inbox', 0, 1, ['a1']);
    assert.strictEqual(page.js.currentFolder, 'Inbox');
    page.location.hash = '#Inbox0/a1/x';
    page.js.requestMail = () => {};
    page.js.onHashChanged();
    assert.strictEqual(page.requests.length, 0, 'the list is there already');
});

test('a list is loaded again after an error', () => {
    const page = open('Inbox', 0, 1, ['a1']);
    for (const folder of ['Trash', 'Trash0', 'Inbox']) {
        page.location.hash = '#' + folder;
        page.js.onHashChanged();
        page.requests.shift().error({}, 'error', 'failed');
    }
});

test('a removal ends after the list of another folder failed', () => {
    const page = open('Trash', 0, 1, ['a1']);
    page.js.removeMail('a1');
    const [removal] = page.take('DELETE', ['a1']);
    page.js.updateMailList('Inbox', 0);
    page.requests.shift().error({}, 'error', 'failed');
    removal.success();
    assert.strictEqual(page.requests.length, 0);
});

test('another folder is opened during the removal', () => {
    const page = open('Trash', 1, 120, ['a1']);
    page.js.removeMail('a1');
    const [removal] = page.take('DELETE', ['a1']);
    page.js.updateMailList('Inbox', 0);
    const late = page.requests.shift();
    removal.success();
    page.answer('Inbox', 0, 1, ['b1']);
    late.success(JSON.stringify({total: 500, html: row('c1')}));
    assert.deepStrictEqual(page.rows(), ['b1']);
    assert.strictEqual(page.js.currentFolder, 'Inbox');
    assert.strictEqual(page.pager(), '1/1');
    late.error({}, 'error', 'failed');
    assert.deepStrictEqual(page.rows(), ['b1']);
});

test('opening a mail marks it read unless it is locked', () => {
    const page = open('Inbox', 0, 2, ['a1', 'a2']);
    page.addClass('#maila1', 'unread');
    page.addClass('#maila2', 'unread');

    page.js.requestMail('a1');
    const [readable] = page.take('GET', ['a1']);
    readable.success('readable details', 'success', {getResponseHeader: () => null});
    assert.ok(page.hasClass('#readListIcona1', 'icon-read'));
    assert.ok(page.hasClass('#maila1', 'read'));
    assert.ok(!page.hasClass('#maila1', 'unread'));
    assert.strictEqual(page.html('#mailDetails'), 'readable details');
    assert.strictEqual(page.js.currentMail, 'a1');

    page.js.requestMail('a2');
    const [locked] = page.take('GET', ['a2']);
    locked.success('locked details', 'success', {getResponseHeader: () => 'true'});
    assert.ok(!page.hasClass('#readListIcona2', 'icon-read'));
    assert.ok(!page.hasClass('#maila2', 'read'));
    assert.ok(page.hasClass('#maila2', 'unread'));
    assert.strictEqual(page.html('#mailDetails'), 'locked details');
    assert.strictEqual(page.js.currentMail, 'a2');
});

test('an encrypted attachment explains how to recover it', () => {
    const page = open('Inbox', 0, 1, ['a1']);
    page.js.downloadAttachment('a1', 'file');
    page.requests.shift().error({status: 423}, 'error', 'failed');
    assert.deepStrictEqual(page.toasts, [{
        severity: 2,
        message: 'The attachment is encrypted. Sign in again, or enter your recovery key in the settings under Security.',
    }]);

    page.js.downloadAttachment('a2', 'file');
    page.requests.shift().error({status: 500}, 'error', 'failed');
    assert.deepStrictEqual(page.toasts[1], {
        severity: 2,
        message: 'Unable to download attachment: failed error',
    });
});

test('a pasted address is only text', () => {
    const page = load('#Inbox0');
    const address = `<img src=x onerror="alert(1)">'); alert(2); ('`;
    page.js.addToEmail(address);
    page.js.addToEmail('bob@example.net');
    assert.deepStrictEqual(page.inserted.map(chip => chip.children[0].state.text), [address, 'bob@example.net']);
    assert.ok(page.inserted[0].classes.invalid && page.inserted[1].classes.valid);
    assert.strictEqual(page.inserted[0].attr.id, 'toEmail0');
    // The button removes its own address.
    page.inserted[0].children[1].state.events.click();
    assert.deepStrictEqual(Array.from(page.js.toEmailList), ['bob@example.net']);
});

test('a mail of the same weekday last week has a date', () => {
    const page = load('#Inbox0');
    const day = 24 * 60 * 60;
    // In the middle of a month, so that the weeks before are in the same one.
    const now = Date.UTC(2026, 5, 16, 12) / 1000;
    page.js.Date = class extends Date {
        constructor(...args) { super(...(args.length ? args : [now * 1000])); }
    };
    const texts = [0, 7, 14].map(days => {
        page.js.localDate('date' + days, now - days * day);
        return page.text('#date' + days);
    });
    assert.match(texts[0], /:/);
    assert.doesNotMatch(texts[1], /:/);
    assert.doesNotMatch(texts[2], /:/);
});

test('an unknown address opens the inbox', () => {
    const page = load('#123');
    page.js.onHashChanged();
    assert.strictEqual(page.location.hash, 'Inbox');
});

test('a mail that leaves the selection is unchecked', () => {
    const page = open('Inbox', 0, 2, ['a1', 'a2']);
    page.js.addToSelectionList('a1');
    assert.ok(page.checked('a1'));
    page.js.removeFromSelectionList('a1');
    assert.ok(!page.checked('a1'));
});

test('every separator ends an address', () => {
    const page = load('#Inbox0');
    let text = '';
    page.js.$ = (old => selector => {
        const self = old(selector);
        if (selector == '#toEmailField') {
            self.val = value => { if (value === undefined) return text; text = value; return self; };
        }
        return self;
    })(page.js.$);
    for (const key of 'a@example.net, b@example.net, ') {
        text += key;
        page.js.toEmailFieldChanged({target: {selectionStart: text.length}});
    }
    assert.deepStrictEqual(Array.from(page.js.toEmailList), ['a@example.net', 'b@example.net']);
});
