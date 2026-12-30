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


// Tests of ../js/index.js with small fakes of jQuery, api.js and view.js: node --test index_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

// settle waits until all promises have run.
const settle = async () => {
    for (let i = 0; i < 5; i++) {
        await new Promise(resolve => setImmediate(resolve));
    }
};
const failed = {code: 'INTERNAL', reason: '', text: 'failed'};
const mail = id => ({id: id, folder: 'Inbox'});

// load runs index.js. Calls wait in page.requests until they are answered.
function load(hash) {
    const elements = {};
    let rows = [];
    const inserted = [];
    // The fake view.js returns the ids instead of elements.
    const idsOf = content => content && content.ids || [];
    const element = function(selector) {
        const row = /^#mail([0-9a-f]+)$/.exec(selector);
        const isList = selector == '#mailList';
        const state = elements[selector] = (selector[0] != '<' && elements[selector]) || {text: '', prop: {}, css: {}, attr: {}, classes: {}, events: {}, children: [], value: ''};
        // The checkboxes are part of the rows, new ones aren't checked.
        const uncheck = ids => ids.forEach(id => delete elements['#mailCheckbox' + id]);
        const self = {
            length: row && !rows.includes(row[1]) ? 0 : 1,
            text: value => {
                if (value === undefined) {
                    return state.text;
                }
                state.text = value;
                state.children = [];
                if (isList) {
                    rows = [];
                }
                return self;
            },
            html: () => { throw new Error('html() with data'); },
            empty: () => self.text(''),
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
            val: value => {
                if (value === undefined) {
                    return state.value;
                }
                state.value = value;
                return self;
            },
            addClass: name => { state.classes[name] = true; return self; },
            removeClass: name => { delete state.classes[name]; return self; },
            remove: () => {
                rows = rows.filter(id => !row || id != row[1]);
                const chip = inserted.findIndex(item => '#' + item.attr.id == selector);
                if (chip >= 0) {
                    inserted.splice(chip, 1);
                }
                return self;
            },
            append: child => {
                state.children.push(child);
                if (isList) {
                    rows = rows.concat(idsOf(child));
                    uncheck(idsOf(child));
                }
                return self;
            },
            prepend: child => {
                if (isList) {
                    rows = idsOf(child).concat(rows);
                    uncheck(idsOf(child));
                }
                return self;
            },
            replaceWith: child => {
                assert.ok(row && rows.includes(row[1]), selector + ' is replaced');
                rows.splice(rows.indexOf(row[1]), 1, ...idsOf(child));
                uncheck(idsOf(child));
                return self;
            },
            insertBefore: target => { state.before = target; inserted.push(state); return self; },
            each: callback => {
                rows.forEach(id => callback.call({id: 'mailCheckbox' + id}));
                return self;
            },
            hasClass: name => state.classes[name] === true,
        };
        self.on = (name, callback) => { state.events[name] = callback; return self; };
        self.state = state;
        self[0] = {get open() { return state.open === true; }, showModal: () => { state.open = true; }, close: () => { state.open = false; }, focus: () => { state.focused = true; }, setSelectionRange: (from, to) => { state.selection = [from, to]; }};
        self.ready = callback => { ready = callback; return self; };
        for (const name of ['show', 'hide']) {
            self[name] = () => self;
        }
        return self;
    };
    const $ = selector => element(typeof selector == 'string' ? selector : 'object');
    let ready = null;
    const requests = [];
    const toasts = [];
    const subscriptions = [];
    const downloads = [];
    const call = name => (request, options) => new Promise((resolve, reject) => {
        requests.push({name: name, request: {...request}, options: options, resolve: resolve, reject: reject});
    });
    const api = {
        background: {background: true},
        failure: error => error,
        mail: {downloadAttachment: request => page.download(request)},
        subscribe: (mailbox, handlers) => {
            subscriptions.push({mailbox: mailbox, handlers: handlers});
            return () => {};
        },
    };
    for (const name of ['getAccount', 'listFolders', 'getFolderStat', 'listMails', 'getMail', 'updateMail', 'deleteMail', 'getTrash', 'emptyTrash', 'sendMail']) {
        api.mail[name] = call(name);
    }
    const location = {hash: hash || '', pathname: '/m/0'};
    const replaced = [];
    const context = vm.createContext({
        $: $,
        api: api,
        drawMailList: (mails, search, headersOnly) => {
            page.drawn.push({search: search && {...search}, headersOnly: headersOnly});
            return {ids: Array.from(mails, m => m.id)};
        },
        mailRow: (m, showFolder) => { page.rowFolders.push(showFolder); return {ids: [m.id]}; },
        drawFolders: folders => ({folders: Array.from(folders, stat => stat.folder)}),
        drawDetails: answer => ({details: answer.mail.id}),
        document: {
            createElement: () => {
                const link = {click: () => downloads.push({name: link.download, blob: link.href}), remove: () => {}};
                return link;
            },
            body: {append: () => {}},
        },
        window: {location: location, URL: {createObjectURL: blob => blob, revokeObjectURL: () => {}}},
        history: {replaceState: (state, title, url) => { replaced.push(url); location.hash = url; }},
        console: {log: () => {}},
        Severity: {Normal: 1, Warning: 2, Critical: 3},
        showToast: (severity, message) => { toasts.push({severity: severity, message: message}); },
        Blob: Blob,
        TextEncoder: TextEncoder,
        AbortController: AbortController,
    });
    context.window.history = context.history;
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/index.js'), 'utf8'), context);
    context.mailbox = '0';
    context.mailboxAddress = 'alice@example.com';
    context.maxMailSize = 1000;
    // Not under test, they need more of a browser.
    const setDetailsVisible = context.setDetailsVisible;
    context.setDetailsVisible = () => {};
    const setMailNewVisible = context.setMailNewVisible;
    context.setMailNewVisible = () => {};
    const page = {
        js: context,
        requests: requests,
        location: location,
        replaced: replaced,
        rows: () => rows,
        realDetails: () => { context.setDetailsVisible = setDetailsVisible; },
        realMailNew: () => { context.setMailNewVisible = setMailNewVisible; },
        toasts: toasts,
        inserted: inserted,
        subscriptions: subscriptions,
        drawn: [], // what drawMailList got
        rowFolders: [], // the second arguments of mailRow
        downloads: downloads,
        download: async function*() { throw failed; },
        ready: () => ready(),
        events: selector => Object.keys(element(selector).state.events),
        state: selector => element(selector).state,
        attr: (selector, name) => element(selector).attr(name),
        text: selector => elements[selector].text,
        val: (selector, value) => element(selector).val(value),
        children: selector => element(selector).state.children,
        addClass: (selector, name) => element(selector).addClass(name),
        hasClass: (selector, name) => element(selector).hasClass(name),
        isOpen: selector => element(selector).state.open === true,
        disabled: selector => element(selector).prop('disabled'),
        checked: id => element('#mailCheckbox' + id).prop('checked') === true,
        pager: () => elements['#currentPageIndex'].text + '/' + elements['#totalPageCount'].text,
        // answer takes the oldest request, which has to be for this list.
        answer: async (folder, page, total, ids, options) => {
            const request = requests.shift();
            assert.ok(request, 'no request');
            assert.strictEqual(request.name, 'listMails');
            assert.deepStrictEqual(request.request, {mailbox: 'alice@example.com', folder: folder, page: page});
            const {signal, ...others} = request.options;
            assert.strictEqual(signal.aborted, false);
            assert.deepStrictEqual(others, {...options});
            request.resolve({mails: ids.map(mail), total: total, pageSize: 50});
            await settle();
        },
        // take takes the oldest requests, which have to be for single mails.
        take: (name, ids, fields) => {
            const taken = requests.splice(0, ids.length);
            assert.deepStrictEqual(taken.map(request => request.name), ids.map(() => name));
            assert.deepStrictEqual(taken.map(request => request.request), ids.map(id => ({id: id, ...fields})));
            return taken;
        },
        succeed: async (request, answer) => { request.resolve(answer || {}); await settle(); },
        fail: async (request, failure) => { request.reject(failure || failed); await settle(); },
    };
    return page;
}

async function open(folder, page, total, ids) {
    const loaded = load('#' + folder + page);
    loaded.js.updateMailList(folder, page);
    await loaded.answer(folder, page, total, ids);
    return loaded;
}

// start runs the page until it has the account.
async function start(pathname, mailboxes, receiveOnly) {
    const page = load('#Inbox0');
    page.location.pathname = pathname;
    page.stored = {};
    page.js.sessionStorage = {setItem: (name, value) => { page.stored[name] = value; }};
    page.js.loadStatusLine = async mailbox => { // of account.js
        page.status = mailbox;
        return mailboxes && {mailboxes: mailboxes, maxMailSize: 2000, receiveOnly: receiveOnly || []};
    };
    page.ready();
    await settle();
    return page;
}

// The fake has no function that jQuery 4 removed.
test('page starts with jQuery 4', async () => {
    const page = await start('/m/2', ['alice@example.com', 'b@example.com', 'c@example.com']);
    assert.strictEqual(page.status, '2');
    assert.strictEqual(page.js.mailbox, '2');
    assert.strictEqual(page.js.mailboxAddress, 'c@example.com');
    assert.strictEqual(page.js.maxMailSize, 2000);
    assert.deepStrictEqual(page.stored, {mailbox: '2'});
    assert.ok(page.events('object').includes('hashchange'));
    assert.deepStrictEqual(page.events('#mailNewButton'), ['click']);
    assert.deepStrictEqual(page.events('#toEmailField'), ['input', 'keydown']);
    assert.deepStrictEqual(page.events('#ccEmailField'), ['input', 'keydown']);
    assert.deepStrictEqual(page.events('#search'), ['submit']);
    assert.deepStrictEqual(page.events('#searchScope'), ['change']);
    assert.deepStrictEqual(page.events('#searchClear'), ['click']);
    assert.deepStrictEqual(page.subscriptions.map(subscription => subscription.mailbox), ['c@example.com']);
    assert.deepStrictEqual(page.requests.map(request => request.name).sort(), ['listFolders', 'listMails']);
    for (const request of page.requests) {
        assert.strictEqual(request.request.mailbox, 'c@example.com');
        assert.strictEqual((request.options || {}).background, undefined, 'the user opened the page');
    }
});

test('a mailbox that does not exist', async () => {
    const page = await start('/m/2', ['alice@example.com']);
    assert.strictEqual(page.location.href, '/m/0');
    assert.strictEqual(page.requests.length + page.subscriptions.length, 0);

    const first = await start('/m/0', []);
    assert.strictEqual(first.location.href, undefined, 'it would load for ever');
    assert.strictEqual(first.requests.length + first.subscriptions.length, 0);
});

test('the account can not be read', async () => {
    const page = await start('/m/2', null); // account.js has shown the error
    assert.strictEqual(page.location.href, undefined);
    assert.strictEqual(page.text('#mailList'), 'Unable to load message list');
    assert.strictEqual(page.requests.length + page.subscriptions.length, 0);
});

test('folders and counters', async () => {
    const page = await start('/m/0', ['alice@example.com']);
    const folders = page.requests.find(request => request.name == 'listFolders');
    await page.succeed(folders, {folders: [{folder: 'Inbox', total: 3, unread: 2}, {folder: 'Trash', total: 1, unread: 0}]});
    assert.deepStrictEqual(page.children('#folders'), [{folders: ['Inbox', 'Trash']}]);

    const {stats} = page.subscriptions[0].handlers;
    stats([{folder: 'Inbox', total: 3, unread: 1}, {folder: 'Trash', total: 1, unread: 0}]);
    assert.strictEqual(page.text('#folderStatsInbox'), 1);
    assert.ok(page.hasClass('#folderInbox', 'unread'));
    assert.strictEqual(page.text('#folderStatsTrash'), '');
    assert.ok(!page.hasClass('#folderTrash', 'unread'));
});

test('a new mail', async () => {
    const page = await start('/m/0', ['alice@example.com']);
    page.requests.splice(page.requests.findIndex(request => request.name == 'listFolders'), 1);
    await page.answer('Inbox', 0, 2, ['a1', 'a2']);
    const {handlers} = page.subscriptions[0];
    page.js.addToSelectionList('a2');
    handlers.mail(mail('b1'));
    assert.deepStrictEqual(page.rows(), ['b1', 'a1', 'a2']);
    handlers.mail(mail('a2'));
    assert.deepStrictEqual(page.rows(), ['b1', 'a1', 'a2'], 'the list had it already');
    assert.ok(page.checked('a2'), 'it is still selected');
    handlers.mail({id: 'c1', folder: 'Sent'});
    handlers.mail({id: 'c2', folder: 'Inbox', spam: true});
    assert.deepStrictEqual(page.rows(), ['b1', 'a1', 'a2']);
});

test('after a new connection the page loads what it missed', async () => {
    const page = await start('/m/0', ['alice@example.com']);
    page.requests.splice(page.requests.findIndex(request => request.name == 'listFolders'), 1);
    await page.answer('Inbox', 0, 2, ['a1', 'a2']);
    page.js.addToSelectionList('a2');
    const {handlers} = page.subscriptions[0];
    handlers.connected(false);
    assert.strictEqual(page.requests.length, 0, 'the page is new');
    handlers.connected(true);
    const folders = page.requests.splice(page.requests.findIndex(request => request.name == 'listFolders'), 1)[0];
    assert.strictEqual(folders.options, page.js.api.background);
    await page.answer('Inbox', 0, 3, ['b1', 'a1', 'a2'], page.js.api.background);
    assert.deepStrictEqual(page.rows(), ['b1', 'a1', 'a2']);
    assert.ok(page.checked('a2'));
    assert.strictEqual(page.requests.length, 0);
});

test('number of pages', async () => {
    for (const [total, pages] of [[0, 1], [1, 1], [49, 1], [50, 1], [51, 2], [100, 2], [101, 3]]) {
        assert.strictEqual((await open('Inbox', 0, total, ['a1'])).pager(), '1/' + pages, total + ' mails');
    }
});

test('removing all mails of a page loads the next ones once', async () => {
    const page = await open('Trash', 0, 120, ['a1', 'a2', 'a3']);
    ['a1', 'a2', 'a3'].forEach(page.js.addToSelectionList);
    page.js.removeSelection();
    const [first, second, third] = page.take('deleteMail', ['a1', 'a2', 'a3']);
    await page.succeed(first);
    await page.succeed(third);
    assert.deepStrictEqual(page.rows(), ['a2']);
    assert.strictEqual(page.requests.length, 0, 'loaded too early');
    await page.succeed(second);
    await page.answer('Trash', 0, 70, ['b1', 'b2']);
    assert.strictEqual(page.requests.length, 0);
    assert.deepStrictEqual(page.rows(), ['b1', 'b2']);
    assert.strictEqual(page.pager(), '1/2');
    assert.ok(!page.checked('b1'));
});

test('removing one mail keeps the page and the selection', async () => {
    const page = await open('Inbox', 1, 120, ['a1', 'a2', 'a3']);
    page.js.addToSelectionList('a1');
    page.js.addToSelectionList('a2');
    let removed = '';
    page.js.removeMail('a3', id => { removed = id; });
    await page.succeed(page.take('updateMail', ['a3'], {trash: true})[0]);
    assert.strictEqual(removed, 'a3');
    await page.answer('Inbox', 1, 119, ['a1', 'b1']); // a2 was removed elsewhere
    assert.deepStrictEqual(Array.from(page.js.selectionList), ['a1']);
    assert.ok(page.checked('a1'));
    assert.strictEqual(page.pager(), '2/3');
    page.js.updateMailList('Inbox', 1);
    await page.answer('Inbox', 1, 119, ['a1', 'b1']);
    assert.strictEqual(page.js.selectionList.length, 0, 'only a refresh keeps the selection');
    assert.ok(!page.checked('a1'));
});

test('restoring loads the list', async () => {
    const page = await open('Trash', 0, 51, ['a1', 'a2']);
    page.js.addToSelectionList('a1');
    page.js.addToSelectionList('a2');
    page.js.restoreSelection();
    const [first, second] = page.take('updateMail', ['a1', 'a2'], {trash: false});
    await page.succeed(first);
    assert.strictEqual(page.requests.length, 0, 'loaded too early');
    await page.succeed(second);
    await page.answer('Trash', 0, 49, ['b1']);
    assert.strictEqual(page.requests.length, 0);
    assert.deepStrictEqual(page.rows(), ['b1']);
    assert.strictEqual(page.pager(), '1/1');
});

test('the last page is gone', async () => {
    const page = await open('Trash', 2, 101, ['a1']);
    page.location.hash = '#Trash2/a1';
    page.js.removeMail('a1');
    await page.succeed(page.take('deleteMail', ['a1'])[0]);
    await page.answer('Trash', 2, 100, ['b1']); // the server answers with the last page
    assert.strictEqual(page.location.hash, '#Trash1/a1');
    assert.deepStrictEqual(page.replaced, ['#Trash1/a1'], 'Back would lead to the missing page');
    assert.strictEqual(page.requests.length, 0);
    assert.deepStrictEqual(page.rows(), ['b1']);
    assert.strictEqual(page.pager(), '2/2');
    page.js.requestMail = () => {};
    page.js.onHashChanged();
    assert.strictEqual(page.requests.length, 0, 'the list is there already');
    page.js.nextPage();
    assert.strictEqual(page.location.hash, 'Trash1');
});

test('the folder is empty', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    page.js.removeMail('a1');
    await page.succeed(page.take('deleteMail', ['a1'])[0]);
    await page.answer('Trash', 0, 0, []);
    assert.strictEqual(page.requests.length, 0);
    assert.strictEqual(page.pager(), '1/1');
});

test('failed removals', async () => {
    const page = await open('Trash', 0, 2, ['a1', 'a2']);
    page.js.removeMail('a1');
    await page.fail(page.take('deleteMail', ['a1'])[0]);
    assert.strictEqual(page.requests.length, 0, 'nothing was removed');
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to remove mail: failed'}]);
    page.js.removeMail('a1');
    page.js.removeMail('a2');
    const [first, second] = page.take('deleteMail', ['a1', 'a2']);
    await page.succeed(first);
    await page.fail(second);
    await page.answer('Trash', 0, 1, ['a2']);
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 3, message: '1 mail deleted. Unable to remove mail: failed'});
    assert.deepStrictEqual(page.rows(), ['a2']);
    page.js.restoreMail('a2');
    await page.fail(page.take('updateMail', ['a2'], {trash: false})[0]);
    assert.strictEqual(page.requests.length, 0, 'nothing was restored');
    page.js.restoreMail('a2');
    await page.succeed(page.take('updateMail', ['a2'], {trash: false})[0]);
    await page.answer('Trash', 0, 0, []);
});

test('the number of deleted mails', async () => {
    const page = await open('Trash', 0, 3, ['a1', 'a2', 'a3']);
    ['a1', 'a2', 'a3'].forEach(page.js.addToSelectionList);
    page.js.removeSelection();
    const [first, second, third] = page.take('deleteMail', ['a1', 'a2', 'a3']);
    await page.succeed(first);
    await page.succeed(second);
    assert.deepStrictEqual(page.toasts, []);
    await page.succeed(third);
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: '3 mails deleted'}]);
});

test('the number of mails moved to the trash', async () => {
    const page = await open('Inbox', 0, 3, ['a1', 'a2', 'a3']);
    page.js.removeMail('a1');
    await page.succeed(page.take('updateMail', ['a1'], {trash: true})[0]);
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 1, message: '1 mail moved to trash'});
    await page.answer('Inbox', 0, 2, ['a2', 'a3']);
    page.js.addToSelectionList('a2');
    page.js.addToSelectionList('a3');
    page.js.removeSelection();
    const [first, second] = page.take('updateMail', ['a2', 'a3'], {trash: true});
    await page.succeed(first);
    await page.succeed(second);
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 1, message: '2 mails moved to trash'});
});

test('the number of restored mails', async () => {
    const page = await open('Trash', 0, 2, ['a1', 'a2']);
    page.js.addToSelectionList('a1');
    page.js.addToSelectionList('a2');
    page.js.restoreSelection();
    const [first, second] = page.take('updateMail', ['a1', 'a2'], {trash: false});
    await page.succeed(first);
    await page.succeed(second);
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: '2 mails restored'}]);
});

test('spam', async () => {
    const page = await open('Inbox', 0, 3, ['a1', 'a2', 'a3']);
    assert.strictEqual(page.hasClass('#main', 'spam'), false);
    page.js.addToSelectionList('a1');
    page.js.addToSelectionList('a2');
    page.js.markSelection(true);
    const [first, second] = page.take('updateMail', ['a1', 'a2'], {spam: true});
    await page.succeed(first);
    await page.succeed(second);
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: '2 mails marked as spam'}]);
    assert.deepStrictEqual(page.rows(), ['a3']);
    await page.answer('Inbox', 0, 1, ['a3']);
    page.js.markSpam('a3', true);
    await page.fail(page.take('updateMail', ['a3'], {spam: true})[0]);
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 3, message: 'Unable to mark mail as spam: failed'});
    assert.deepStrictEqual(page.rows(), ['a3']);

    const spam = await open('Spam', 0, 1, ['a1']);
    assert.strictEqual(spam.hasClass('#main', 'spam'), true);
    spam.js.$('#maila1').addClass('spamMail');
    spam.js.addToSelectionList('a1');
    spam.js.markSelection(false);
    await spam.succeed(spam.take('updateMail', ['a1'], {spam: false})[0]);
    assert.deepStrictEqual(spam.toasts, [{severity: 1, message: '1 mail marked as not spam'}]);
    assert.deepStrictEqual(spam.rows(), []);
});

test('spam among the results of all mails', async () => {
    const page = await searched('#Spam0?all=x', 3, ['a1', 'a2', 'a3']);
    assert.strictEqual(page.hasClass('#main', 'spam'), false);
    assert.strictEqual(page.hasClass('#main', 'allMails'), true);
    page.js.$('#maila2').addClass('sentMail');
    page.js.$('#maila3').addClass('spamMail');
    page.js.addToSelectionList('a2');
    page.js.markSelection(true);
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 2, message: "Sent mails can't be marked as spam"});
    page.js.markSelection(false);
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 2, message: 'This is not marked as spam'});
    assert.strictEqual(page.requests.length, 0);
    page.js.addToSelectionList('a1');
    page.js.addToSelectionList('a3');
    page.js.markSelection(true);
    await page.succeed(page.take('updateMail', ['a1'], {spam: true})[0]);
    assert.deepStrictEqual(page.rows(), ['a1', 'a2', 'a3'], 'it is still a result');
    assert.ok(!page.checked('a1') && page.checked('a3'));
    await found(page, 'Spam', 0, 'x', true, 3, ['a1', 'a2', 'a3']);
    page.js.$('#maila3').addClass('spamMail');
    page.js.markSelection(false);
    page.take('updateMail', ['a3'], {spam: false});
});

test('the buttons follow the folder', async () => {
    for (const folder of ['Inbox', 'Spam', 'Sent', 'Trash']) {
        const page = await open(folder, 0, 1, ['a1']);
        const classes = ['spam', 'sent', 'trash', 'allMails'].filter(name => page.hasClass('#main', name));
        assert.deepStrictEqual(classes, folder == 'Inbox' ? [] : [folder.toLowerCase()]);
    }
});

test('a new mail in the spam folder', async () => {
    const page = await open('Spam', 0, 1, ['a1']);
    page.js.showNewMail(mail('b1'));
    assert.deepStrictEqual(page.rows(), ['a1']);
    page.js.showNewMail({id: 'b2', folder: 'Inbox', spam: true});
    assert.deepStrictEqual(page.rows(), ['b2', 'a1']);
});

test('late answers leave what the user opened meanwhile', async () => {
    for (const [name, change] of [['markSpam', {spam: true}], ['removeMail', {trash: true}], ['restoreMail', {trash: false}]]) {
        for (const [opened, left] of [['a2', 'Inbox0/a2'], ['mailNew', 'Inbox0/mailNew'], ['a1', 'Inbox0']]) {
            const page = await open('Inbox', 0, 2, ['a1', 'a2']);
            page.location.hash = '#Inbox0/' + opened;
            page.js.onHashChanged();
            page.requests.splice(0);
            if (name == 'markSpam') {
                page.js.markSpam('a1', true, page.js.closeMail);
            } else {
                page.js[name]('a1', page.js.closeMail);
            }
            await page.succeed(page.take('updateMail', ['a1'], change)[0]);
            assert.strictEqual(page.location.hash.replace('#', ''), left, name + ' ' + opened);
        }
    }
});

test('the other folder is open before the mark is set', async () => {
    const page = await open('Inbox', 0, 2, ['a1', 'a2']);
    page.js.markSpam('a1', true);
    page.js.markSpam('a2', true);
    const [first] = page.take('updateMail', ['a1', 'a2'], {spam: true});
    page.location.hash = '#Spam0';
    page.js.onHashChanged();
    await page.answer('Spam', 0, 1, ['a1']);
    page.js.addToSelectionList('a1');
    await page.succeed(first);
    assert.deepStrictEqual(page.rows(), ['a1']);
    assert.ok(page.checked('a1'));
});

test('the search in all mails ends before the mark is set', async () => {
    const page = await searched('#Spam0?all=x', 2, ['a1', 'a2']);
    page.js.markSpam('a1', true);
    page.js.markSpam('a2', true);
    const [first] = page.take('updateMail', ['a1', 'a2'], {spam: true});
    page.location.hash = '#Spam0';
    page.js.onHashChanged();
    await page.answer('Spam', 0, 1, ['a1']);
    page.js.addToSelectionList('a1');
    await page.succeed(first);
    assert.deepStrictEqual(page.rows(), ['a1']);
    assert.ok(page.checked('a1'));
});

test('some mails fail', async () => {
    const page = await open('Inbox', 0, 4, ['a1', 'a2', 'a3', 'a4']);
    ['a1', 'a2', 'a3', 'a4'].forEach(page.js.addToSelectionList);
    page.js.removeSelection();
    const [first, second, third, fourth] = page.take('updateMail', ['a1', 'a2', 'a3', 'a4'], {trash: true});
    await page.fail(first);
    await page.fail(second);
    await page.succeed(third);
    await page.succeed(fourth);
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: '2 mails moved to trash. Unable to remove 2 mails: failed'}]);
    await page.answer('Inbox', 0, 2, ['a1', 'a2']);
    page.js.restoreMail('a1');
    page.js.restoreMail('a2');
    const [firstRestore, secondRestore] = page.take('updateMail', ['a1', 'a2'], {trash: false});
    await page.fail(firstRestore);
    await page.fail(secondRestore);
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 3, message: 'Unable to restore 2 mails: failed'});
    assert.strictEqual(page.requests.length, 0);
});

test('deleted and restored at the same time', async () => {
    const page = await open('Trash', 0, 2, ['a1', 'a2']);
    page.js.removeMail('a1');
    page.js.restoreMail('a2');
    const [deletion] = page.take('deleteMail', ['a1']);
    const [restoration] = page.take('updateMail', ['a2'], {trash: false});
    await page.succeed(deletion);
    await page.succeed(restoration);
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: '1 mail deleted, 1 mail restored'}]);
});

test('the folder changes before the answer', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    page.js.removeMail('a1');
    const [request] = page.take('deleteMail', ['a1']);
    page.js.currentFolder = 'Inbox';
    await page.succeed(request);
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: '1 mail deleted'}]);
});

test('a failure without a reason', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    page.js.removeMail('a1');
    const [request] = page.take('deleteMail', ['a1']);
    await page.fail(request, {code: 'INTERNAL', reason: '', text: ''});
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to remove mail: '}]);
    assert.strictEqual(page.requests.length, 0);
});

test('removing and restoring fail', async () => {
    const page = await open('Trash', 0, 3, ['a1', 'a2', 'a3']);
    page.js.removeMail('a1');
    page.js.currentFolder = 'Inbox';
    page.js.removeMail('a2');
    page.js.restoreMail('a3');
    const [firstDeletion] = page.take('deleteMail', ['a1']);
    const [secondRemoval] = page.take('updateMail', ['a2'], {trash: true});
    const [restoration] = page.take('updateMail', ['a3'], {trash: false});
    await page.fail(firstDeletion);
    await page.fail(secondRemoval);
    await page.fail(restoration, {code: 'UNAVAILABLE', reason: '', text: 'the last reason'});
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to remove 2 mails, Unable to restore mail: the last reason'}]);
});

test('going to another folder and back at once', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    page.location.hash = '#Trash';
    page.js.onHashChanged();
    const late = page.requests.shift();
    page.location.hash = '#Inbox';
    page.js.onHashChanged();
    await page.succeed(late, {mails: [mail('b1')], total: 1, pageSize: 50});
    assert.deepStrictEqual(page.rows(), ['a1']);
    await page.answer('Inbox', 0, 1, ['a1']);
    assert.strictEqual(page.js.currentFolder, 'Inbox');
    page.location.hash = '#Inbox0/a1/x';
    page.js.requestMail = () => {};
    page.js.onHashChanged();
    assert.strictEqual(page.requests.length, 0, 'the list is there already');
});

test('a list is loaded again after an error', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    for (const folder of ['Trash', 'Trash0', 'Inbox']) {
        page.location.hash = '#' + folder;
        page.js.onHashChanged();
        await page.fail(page.requests.shift());
        assert.strictEqual(page.text('#mailList'), 'Unable to load message list');
        assert.strictEqual(page.location.hash, '#' + folder);
    }
});

test('a folder that does not exist opens the inbox', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    page.location.hash = '#Nothing';
    page.js.onHashChanged();
    await page.fail(page.requests.shift(), {code: 'NOT_FOUND', reason: '', text: 'There is no such folder'});
    assert.match(page.location.hash, /^#?Inbox0$/);
});

test('a removal ends after the list of another folder failed', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    page.js.removeMail('a1');
    const [removal] = page.take('deleteMail', ['a1']);
    page.js.updateMailList('Inbox', 0);
    await page.fail(page.requests.shift());
    await page.succeed(removal);
    assert.strictEqual(page.requests.length, 0);
});

test('another folder is opened during the removal', async () => {
    const page = await open('Trash', 1, 120, ['a1']);
    page.js.removeMail('a1');
    const [removal] = page.take('deleteMail', ['a1']);
    page.js.updateMailList('Inbox', 0);
    const late = page.requests.shift();
    await page.succeed(removal);
    await page.answer('Inbox', 0, 1, ['b1']);
    await page.succeed(late, {mails: [mail('c1')], total: 500, pageSize: 50});
    assert.deepStrictEqual(page.rows(), ['b1']);
    assert.strictEqual(page.js.currentFolder, 'Inbox');
    assert.strictEqual(page.pager(), '1/1');
});

test('a late error of an older list', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    page.js.updateMailList('Inbox', 0);
    const late = page.requests.shift();
    page.js.updateMailList('Inbox', 0);
    await page.answer('Inbox', 0, 1, ['b1']);
    await page.fail(late);
    assert.deepStrictEqual(page.rows(), ['b1']);
});

test('opening a mail marks it read unless it is locked', async () => {
    const page = await open('Inbox', 0, 2, ['a1', 'a2']);
    page.addClass('#maila1', 'unread');
    page.addClass('#maila2', 'unread');

    page.js.requestMail('a1');
    await page.succeed(page.take('getMail', ['a1'])[0], {mail: mail('a1'), locked: false});
    assert.ok(page.hasClass('#readListIcona1', 'icon-read'));
    assert.ok(page.hasClass('#maila1', 'read'));
    assert.ok(!page.hasClass('#maila1', 'unread'));
    assert.deepStrictEqual(page.children('#mailDetails'), [{details: 'a1'}]);
    assert.strictEqual(page.js.currentMail, 'a1');

    page.js.requestMail('a2');
    await page.succeed(page.take('getMail', ['a2'])[0], {mail: mail('a2'), locked: true});
    assert.ok(!page.hasClass('#readListIcona2', 'icon-read'));
    assert.ok(!page.hasClass('#maila2', 'read'));
    assert.ok(page.hasClass('#maila2', 'unread'));
    assert.deepStrictEqual(page.children('#mailDetails'), [{details: 'a2'}]);
    assert.strictEqual(page.js.currentMail, 'a2');

    page.js.requestMail('a3');
    await page.fail(page.take('getMail', ['a3'])[0]);
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to open mail: failed'}]);
});

test('marking a mail as read', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    page.addClass('#maila1', 'read');
    page.js.toggleRead('a1');
    const [request] = page.take('updateMail', ['a1'], {read: false});
    assert.ok(page.hasClass('#maila1', 'read'), 'not before the server has it');
    await page.succeed(request);
    assert.ok(page.hasClass('#maila1', 'unread'));
    assert.ok(!page.hasClass('#maila1', 'read'));
});

test('marking a mail as read fails', async () => {
    const page = await open('Inbox', 0, 3, ['a1', 'a2', 'a3']);
    page.addClass('#maila1', 'unread');
    page.addClass('#maila2', 'unread');
    page.addClass('#maila3', 'unread');
    page.js.setRead('a1', true);
    await page.fail(page.take('updateMail', ['a1'], {read: true})[0]);
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to change the read state: failed'}]);
    assert.ok(page.hasClass('#maila1', 'unread'));
    assert.ok(!page.hasClass('#maila1', 'read'));

    page.js.addToSelectionList('a2');
    page.js.addToSelectionList('a3');
    page.js.toggleSelectionRead();
    const requests = page.take('updateMail', ['a2', 'a3'], {read: true});
    await page.fail(requests[0]);
    await page.succeed(requests[1]);
    assert.strictEqual(page.toasts.length, 2);
    assert.ok(page.hasClass('#maila2', 'unread'));
    assert.ok(page.hasClass('#maila3', 'read'));
    assert.ok(!page.hasClass('#maila3', 'unread'));
});

test('an attachment is put together', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    page.download = async function*(request) {
        assert.strictEqual(request.id, 'f1');
        yield {data: new Uint8Array([1, 2])};
        yield {data: new Uint8Array([3])};
    };
    page.js.downloadAttachment('f1', 'a b.html');
    await settle();
    assert.strictEqual(page.downloads.length, 1);
    const {name, blob} = page.downloads[0];
    assert.strictEqual(name, 'a b.html');
    assert.strictEqual(blob.type, 'application/octet-stream');
    assert.deepStrictEqual([...new Uint8Array(await blob.arrayBuffer())], [1, 2, 3]);
});

test('an encrypted attachment explains how to recover it', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    page.download = async function*() { throw {code: 'FAILED_PRECONDITION', reason: 'MAIL_LOCKED', text: 'locked'}; };
    page.js.downloadAttachment('a1', 'file');
    await settle();
    assert.deepStrictEqual(page.toasts, [{
        severity: 3,
        message: 'The attachment is encrypted. Sign in again, or enter your recovery key in the settings under Security.',
    }]);

    page.download = async function*() { yield {data: new Uint8Array([1])}; throw failed; };
    page.js.downloadAttachment('a2', 'file');
    await settle();
    assert.deepStrictEqual(page.toasts[1], {severity: 3, message: 'Unable to download attachment: failed'});
    assert.strictEqual(page.downloads.length, 0, 'half a file');
});

test('sending a mail', async () => {
    const page = load('#Inbox0');
    page.js.sendNewMail();
    assert.strictEqual(page.requests.length, 0, 'nobody gets it');
    page.js.addRecipient(page.js.recipientFields.to, 'bob@example.net');
    page.js.addRecipient(page.js.recipientFields.to, 'carol@example.net');
    page.val('#newMailSubject', 'Hello');
    page.val('#newMailEditor', 'Line 1\nLine 2');
    page.js.sendNewMail();
    const request = page.requests.shift();
    assert.strictEqual(request.name, 'sendMail');
    assert.deepStrictEqual(Array.from(request.request.to), ['bob@example.net', 'carol@example.net']);
    assert.deepStrictEqual(Array.from(request.request.cc), []);
    assert.strictEqual(request.request.replyToId, '');
    delete request.request.to;
    delete request.request.cc;
    delete request.request.replyToId;
    assert.deepStrictEqual(request.request, {mailbox: 'alice@example.com', subject: 'Hello', text: 'Line 1\nLine 2'});
    await page.fail(request);
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to send email: failed'}]);
    assert.strictEqual(page.val('#newMailEditor'), 'Line 1\nLine 2', 'the text is lost');
    page.js.sendNewMail();
    await page.succeed(page.requests.shift());
    assert.strictEqual(page.toasts[1].severity, 1);
    assert.strictEqual(page.val('#newMailEditor'), '');
    assert.strictEqual(page.val('#newMailSubject'), '');
});

test('a mail that is too large', async () => {
    const page = load('#Inbox0'); // up to 1000 bytes
    page.js.addRecipient(page.js.recipientFields.to, 'bob@example.net');
    page.val('#newMailEditor', 'ä'.repeat(501));
    page.js.sendNewMail();
    assert.strictEqual(page.requests.length, 0);
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'The mail is too large'}]);
    page.val('#newMailEditor', 'ä'.repeat(500));
    page.js.sendNewMail();
    await page.fail(page.requests.shift(), {code: 'RESOURCE_EXHAUSTED', reason: 'MAIL_TOO_LARGE', text: 'no'});
    assert.deepStrictEqual(page.toasts[1], {severity: 3, message: 'The mail is too large'});
});

test('a pasted address is only text', () => {
    const page = load('#Inbox0');
    const address = `<img src=x onerror="alert(1)">'); alert(2); ('`;
    page.js.addRecipient(page.js.recipientFields.to, address);
    page.js.addRecipient(page.js.recipientFields.to, 'bob@example.net');
    assert.deepStrictEqual(page.inserted.map(chip => chip.children[0].state.text), [address, 'bob@example.net']);
    assert.ok(page.inserted[0].classes.invalid && page.inserted[1].classes.valid);
    assert.strictEqual(page.inserted[0].attr.id, 'toEmail0');
    // The button removes its own address.
    page.inserted[0].children[1].state.events.click();
    assert.deepStrictEqual(Array.from(page.js.recipientFields.to.recipients, r => r.address), ['bob@example.net']);
});

test('an unknown address opens the inbox', () => {
    const page = load('#123');
    page.js.onHashChanged();
    assert.strictEqual(page.location.hash, 'Inbox');
});

test('a mail that leaves the selection is unchecked', async () => {
    const page = await open('Inbox', 0, 2, ['a1', 'a2']);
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
        page.js.recipientsChanged(page.js.recipientFields.to, {target: {selectionStart: text.length}});
    }
    assert.deepStrictEqual(Array.from(page.js.recipientFields.to.recipients, r => r.address), ['a@example.net', 'b@example.net']);
});

const opened = fields => ({mail: {id: 'a1', from: '"Bob" <bob@example.net>', subject: 'Hello', date: 1700000000n}, plainText: 'one\r\n\n> old\ntwo\n', locked: false, replyTo: ['bob@example.net'], replyAllCc: ['carol@example.net'], ...fields});
const addresses = field => Array.from(field.recipients, r => r.address);

test('a reply', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.replyToMail(opened(), false);
    assert.strictEqual(page.location.hash, '#Inbox2/mailNew');
    page.js.onHashChanged();
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), ['bob@example.net']);
    assert.deepStrictEqual(addresses(page.js.recipientFields.cc), []);
    assert.strictEqual(page.val('#newMailSubject'), 'Re: Hello');
    assert.strictEqual(page.text('#mailNewTitle'), 'Reply');
    assert.deepStrictEqual(page.state('#newMailEditor').selection, [0, 0]);
    const lines = page.val('#newMailEditor').split('\n');
    assert.deepStrictEqual(lines.slice(0, 2), ['', '']);
    assert.match(lines[2], /^On Nov 1[45], 2023, \d\d:\d\d, "Bob" <bob@example\.net> wrote:$/); // the time zone is that of the machine
    assert.deepStrictEqual(lines.slice(3), ['> one', '>', '>> old', '> two']);
    page.js.sendNewMail();
    const request = page.requests.find(request => request.name == 'sendMail');
    assert.strictEqual(request.request.replyToId, 'a1');
    assert.deepStrictEqual(Array.from(request.request.to), ['bob@example.net']);
});

test('a reply to all', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.replyToMail(opened(), true);
    page.js.onHashChanged();
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), ['bob@example.net']);
    assert.deepStrictEqual(addresses(page.js.recipientFields.cc), ['carol@example.net']);
    page.js.sendNewMail();
    const request = page.requests.find(request => request.name == 'sendMail');
    assert.strictEqual(request.request.replyToId, 'a1');
    assert.deepStrictEqual(Array.from(request.request.cc), ['carol@example.net']);
});

test('the subject of a reply', () => {
    for (const [subject, expected] of [['Re: a', 'Re: a'], ['RE: a', 'RE: a'], ['re:a', 're:a'], ['Regards', 'Re: Regards'], ['', 'Re: ']]) {
        const page = load('#Inbox0/a1');
        page.realMailNew();
        page.js.replyToMail(opened({mail: {...opened().mail, subject: subject}}), false);
        page.js.onHashChanged();
        assert.strictEqual(page.val('#newMailSubject'), expected);
    }
});

test('a new mail after a reply', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.replyToMail(opened(), true);
    page.js.onHashChanged();
    page.location.hash = '#Inbox2';
    page.js.onHashChanged();
    page.js.currentFolder = 'Inbox';
    page.js.currentPage = 2;
    page.js.mailNew();
    page.js.onHashChanged();
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), []);
    assert.deepStrictEqual(addresses(page.js.recipientFields.cc), []);
    assert.strictEqual(page.val('#toEmailField'), '');
    assert.strictEqual(page.val('#ccEmailField'), '');
    assert.strictEqual(page.text('#mailNewTitle'), 'New email');
    page.js.addRecipient(page.js.recipientFields.to, 'x@example.net');
    page.js.sendNewMail();
    const request = page.requests.find(request => request.name == 'sendMail');
    assert.strictEqual(request.request.replyToId, '');
});

test('New email clears an open reply', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.replyToMail(opened(), false);
    page.js.onHashChanged();
    page.js.currentFolder = 'Inbox';
    page.js.currentPage = 2;
    page.js.mailNew();
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), []);
    assert.strictEqual(page.val('#newMailSubject'), '');
    assert.strictEqual(page.text('#mailNewTitle'), 'New email');
    page.js.addRecipient(page.js.recipientFields.to, 'x@example.net');
    page.js.sendNewMail();
    const request = page.requests.find(request => request.name == 'sendMail');
    assert.strictEqual(request.request.replyToId, '');
});

test('a mail without text has no quote', () => {
    for (const plainText of ['', ' \r\n\n']) {
        const page = load('#Inbox0/a1');
        page.realMailNew();
        page.js.replyToMail(opened({plainText: plainText, richText: '<p>html</p>'}), false);
        page.js.onHashChanged();
        assert.strictEqual(page.val('#newMailEditor'), '');
    }
});

test('Forward opens an empty form after a reply', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.replyToMail(opened(), true);
    page.js.onHashChanged();
    assert.deepStrictEqual(page.inserted.map(chip => chip.before), ['#toEmailField', '#ccEmailField']);
    page.location.hash = '#Inbox2';
    page.js.onHashChanged();
    assert.strictEqual(page.inserted.length, 0, 'old recipients stay in the page');
    page.location.hash = '#Inbox2/mailNew';
    page.js.onHashChanged();
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), []);
    assert.deepStrictEqual(addresses(page.js.recipientFields.cc), []);
    assert.strictEqual(page.val('#newMailSubject'), '');
    assert.strictEqual(page.val('#newMailEditor'), '');
    assert.strictEqual(page.text('#mailNewTitle'), 'New email');
    assert.strictEqual(page.js.replyToId, '');
});

test('pasted lists become single addresses', () => {
    const page = load('#Inbox0');
    const to = page.js.recipientFields.to, list = 'a@example.net; b@example.net';
    page.val('#toEmailField', list);
    page.js.recipientKeyDown(to, {keyCode: 9, target: {selectionStart: list.length}});
    assert.deepStrictEqual(addresses(to), ['a@example.net', 'b@example.net']);
    page.val('#toEmailField', 'c@example.net, d@example.net ');
    page.js.recipientsChanged(to, {target: {selectionStart: 29}});
    assert.deepStrictEqual(addresses(to), ['a@example.net', 'b@example.net', 'c@example.net', 'd@example.net']);
    page.js.clearRecipients(to);
    page.val('#toEmailField', '  ');
    page.js.recipientsChanged(to, {target: {selectionStart: 2}});
    assert.deepStrictEqual(addresses(to), []);
    assert.strictEqual(page.disabled('#sendButton'), true);
});

test('a reply that is left before it opens is dropped', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.replyToMail(opened(), false);
    page.location.hash = '#Inbox2'; // both changes come before the first event
    page.js.onHashChanged();
    page.location.hash = '#Inbox2/mailNew';
    page.js.onHashChanged();
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), []);
    assert.strictEqual(page.js.replyToId, '');
});

test('a reply without a usable sender', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.replyToMail(opened({replyTo: []}), true);
    page.js.onHashChanged();
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), []);
    assert.strictEqual(page.disabled('#sendButton'), true, 'only Cc');
    page.val('#toEmailField', '  ');
    page.js.checkSendDisabled();
    assert.strictEqual(page.disabled('#sendButton'), true, 'only spaces');
    page.js.sendNewMail();
    assert.strictEqual(page.requests.find(request => request.name == 'sendMail'), undefined);
});

test('keys in the fields for recipients', async () => {
    const page = await start('/m/0', ['alice@example.com']);
    for (const [name, other] of [['to', 'cc'], ['cc', 'to']]) {
        const field = page.js.recipientFields[name], input = '#' + name + 'EmailField';
        const press = (key, position) => page.state(input).events.keydown({keyCode: key, target: {selectionStart: position}});
        page.js.addRecipient(page.js.recipientFields[other], 'other@example.net');
        page.val(input, 'a@example.netb@example.net');
        press(13, 'a@example.net'.length);
        assert.deepStrictEqual(addresses(field), ['a@example.net']);
        assert.strictEqual(page.val(input), 'b@example.net', 'the text behind the cursor stays');
        press(9, 'b@example.net'.length);
        assert.deepStrictEqual(addresses(field), ['a@example.net', 'b@example.net']);
        assert.strictEqual(page.val(input), '');
        press(8, 3); // in a text
        press(8, 0); // deletes the last character of the text
        assert.strictEqual(addresses(field).length, 2);
        press(8, 0);
        assert.deepStrictEqual(addresses(field), ['a@example.net']);
        press(8, 0);
        press(8, 0);
        assert.deepStrictEqual(addresses(field), []);
        assert.deepStrictEqual(addresses(page.js.recipientFields[other]), ['other@example.net']);
        page.js.clearRecipients(page.js.recipientFields[other]);
    }
});

test('New email drops a reply that was not shown', () => {
    const page = load('#Inbox0/a1');
    page.realMailNew();
    page.js.currentFolder = 'Inbox';
    page.js.currentPage = 2;
    page.js.replyToMail(opened(), false);
    page.js.mailNew();
    page.js.onHashChanged();
    assert.strictEqual(page.location.hash, '#Inbox2/mailNew');
    assert.deepStrictEqual(addresses(page.js.recipientFields.to), []);
    assert.strictEqual(page.val('#newMailEditor'), '');
    assert.strictEqual(page.text('#mailNewTitle'), 'New email');
});

test('typed addresses are sent', () => {
    const page = load('#Inbox0');
    page.val('#toEmailField', 'bob@example.net');
    page.val('#ccEmailField', ' carol@example.net ');
    page.js.sendNewMail();
    const request = page.requests.find(request => request.name == 'sendMail');
    assert.deepStrictEqual(Array.from(request.request.to), ['bob@example.net']);
    assert.deepStrictEqual(Array.from(request.request.cc), ['carol@example.net']);
});

test('a pasted list is sent', () => {
    const page = load('#Inbox0');
    page.val('#toEmailField', 'a@example.net, b@example.net;c@example.net');
    page.js.sendNewMail();
    const request = page.requests.find(request => request.name == 'sendMail');
    assert.deepStrictEqual(Array.from(request.request.to), ['a@example.net', 'b@example.net', 'c@example.net']);
});

test('a typed address enables Send', () => {
    const page = load('#Inbox0');
    page.val('#toEmailField', 'bob');
    page.js.recipientsChanged(page.js.recipientFields.to, {target: {selectionStart: 3}});
    assert.strictEqual(page.disabled('#sendButton'), false);
    page.val('#toEmailField', '');
    page.js.recipientsChanged(page.js.recipientFields.to, {target: {selectionStart: 0}});
    assert.strictEqual(page.disabled('#sendButton'), true);
});

test('chips are removed from their own field', () => {
    const page = load('#Inbox0');
    const to = page.js.recipientFields.to;
    const cc = page.js.recipientFields.cc;
    page.js.addRecipient(cc, 'bob@example.net');
    page.js.addRecipient(cc, 'bob@example.net');
    page.js.addRecipient(to, 'bob@example.net');
    const first = cc.recipients[0].id;
    page.js.removeRecipient(cc, cc.recipients[1].id);
    assert.strictEqual(addresses(to).length, 1);
    assert.strictEqual(addresses(cc).length, 1);
    assert.strictEqual(cc.recipients[0].id, first);
    assert.deepStrictEqual(page.inserted.map(chip => chip.attr.id), [first, to.recipients[0].id]);
});

// next takes the oldest request.
function next(page, name, fields) {
    const request = page.requests.shift();
    assert.strictEqual(request && request.name, name);
    assert.deepStrictEqual(request.request, fields);
    return request;
}

// ask opens the popup.
async function ask(page, total, scope) {
    page.js.openEmptyTrash();
    await page.succeed(next(page, 'getTrash', {mailbox: 'alice@example.com'}), {total: total, scope: scope || 'scope'});
}

// emptyTrash confirms the popup and returns the request.
async function emptyTrash(page, total) {
    await ask(page, total || 3);
    page.js.emptyTrash();
    return next(page, 'emptyTrash', {mailbox: 'alice@example.com', scope: 'scope'});
}

test('empty trash asks first', async () => {
    const page = await open('Trash', 1, 120, ['a1']);
    assert.strictEqual(page.disabled('#emptyTrashButton'), false);
    await ask(page, 120);
    assert.ok(page.isOpen('#emptyTrashDialog'));
    assert.strictEqual(page.text('#emptyTrashText'), 'All 120 mails in the trash of alice@example.com will be deleted forever, on all pages.');
    page.js.closeEmptyTrash();
    assert.ok(!page.isOpen('#emptyTrashDialog'));
    assert.strictEqual(page.requests.length, 0, 'nothing is deleted');

    await ask(page, 1); // the list of the page is older
    assert.strictEqual(page.text('#emptyTrashText'), 'The mail in the trash of alice@example.com will be deleted forever.');
});

test('the button follows the number of mails in the trash', async () => {
    const page = await open('Trash', 0, 0, []);
    assert.strictEqual(page.disabled('#emptyTrashButton'), true);
    page.js.updateFolderStat({folder: 'Inbox', total: 3, unread: 1});
    assert.strictEqual(page.disabled('#emptyTrashButton'), true, 'another folder');
    page.js.updateFolderStat({folder: 'Trash', total: 3, unread: 1});
    assert.strictEqual(page.disabled('#emptyTrashButton'), false);
    page.js.updateMailList('Inbox', 0);
    await page.answer('Inbox', 0, 0, []);
    assert.strictEqual(page.disabled('#emptyTrashButton'), false, 'the inbox is empty, not the trash');
});

test('empty trash', async () => {
    const page = await open('Trash', 2, 120, ['a1', 'a2']);
    page.location.hash = '#Trash2';
    const request = await emptyTrash(page, 120);
    assert.ok(!page.isOpen('#emptyTrashDialog'));
    assert.strictEqual(page.disabled('#emptyTrashButton'), true, 'it is running');
    page.js.updateFolderStat({folder: 'Trash', total: 60, unread: 0});
    assert.strictEqual(page.disabled('#emptyTrashButton'), true, 'it is still running');
    assert.strictEqual(page.toasts.length, 0);
    await page.succeed(request, {deleted: 120});
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: '120 mails deleted'}]);
    await page.answer('Trash', 2, 0, []);
    assert.deepStrictEqual(page.rows(), []);
    assert.strictEqual(page.location.hash, '#Trash0');
    assert.strictEqual(page.pager(), '1/1');
    assert.strictEqual(page.disabled('#emptyTrashButton'), true, 'it is empty');
    assert.strictEqual(page.requests.length, 0);
});

test('empty trash fails', async () => {
    const page = await open('Trash', 0, 3, ['a1', 'a2', 'a3']);
    page.js.addToSelectionList('a3');
    page.location.hash = '#Trash0/a3';
    await page.fail(await emptyTrash(page));
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to empty the trash: failed'}]);
    assert.strictEqual(page.location.hash, 'Trash0', 'the opened mail may be gone or restored');
    await page.answer('Trash', 0, 2, ['a2', 'a3']); // one was deleted before the failure
    assert.deepStrictEqual(page.rows(), ['a2', 'a3']);
    assert.ok(page.checked('a3'));
    assert.strictEqual(page.disabled('#emptyTrashButton'), false);
});

test('empty trash closes an opened mail, but not a new one', async () => {
    const page = await open('Trash', 0, 3, ['a1']);
    page.location.hash = '#Trash0/a1';
    await page.succeed(await emptyTrash(page), {deleted: 1});
    assert.strictEqual(page.location.hash, 'Trash0');
    assert.strictEqual(page.toasts[0].message, '1 mail deleted');
    await page.answer('Trash', 0, 0, []);

    const writing = await open('Trash', 0, 3, ['a1']);
    writing.location.hash = '#Trash0/mailNew';
    await writing.succeed(await emptyTrash(writing), {deleted: 3});
    assert.strictEqual(writing.location.hash, '#Trash0/mailNew');
});

test('another folder is open when the trash is empty', async () => {
    const page = await open('Trash', 0, 3, ['a1']);
    const request = await emptyTrash(page);
    page.js.updateMailList('Inbox', 0);
    await page.answer('Inbox', 0, 1, ['b1']);
    page.location.hash = '#Inbox0/b1';
    await page.succeed(request, {deleted: 3});
    assert.strictEqual(page.toasts[0].message, '3 mails deleted');
    assert.strictEqual(page.location.hash, '#Inbox0/b1');
    assert.strictEqual(page.requests.length, 0);
    assert.deepStrictEqual(page.rows(), ['b1']);
});

test('another folder is loading when the trash is empty', async () => {
    const page = await open('Trash', 0, 3, ['a1']);
    const request = await emptyTrash(page);
    page.location.hash = '#Inbox0';
    page.js.updateMailList('Inbox', 0);
    await page.succeed(request, {deleted: 3});
    await page.answer('Inbox', 0, 1, ['b1']);
    assert.deepStrictEqual(page.rows(), ['b1']);
    assert.strictEqual(page.location.hash, '#Inbox0');
    assert.strictEqual(page.requests.length, 0);
});

test('the list could not be loaded while the trash is emptied', async () => {
    const page = await open('Trash', 0, 3, ['a1']);
    const request = await emptyTrash(page);
    page.js.updateMailList('Trash', 0);
    await page.fail(page.requests.shift());
    await page.succeed(request, {deleted: 3});
    assert.strictEqual(page.toasts[0].message, '3 mails deleted');
    assert.strictEqual(page.requests.length, 0);
    assert.strictEqual(page.disabled('#emptyTrashButton'), false, 'it is not running anymore');
});

test('the trash changes while the popup is open', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    await ask(page, 1);
    page.js.updateFolderStat({folder: 'Trash', total: 1, unread: 1});
    page.js.updateFolderStat({folder: 'Inbox', total: 5, unread: 1});
    assert.ok(page.isOpen('#emptyTrashDialog'), 'the number is the same');
    page.js.updateFolderStat({folder: 'Trash', total: 2, unread: 0});
    assert.ok(!page.isOpen('#emptyTrashDialog'));
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'The trash has changed meanwhile, nothing was deleted'}]);
    page.js.emptyTrash(); // a click that came too late
    assert.strictEqual(page.requests.length, 0);

    await ask(page, 2, 'new scope');
    page.js.emptyTrash();
    next(page, 'emptyTrash', {mailbox: 'alice@example.com', scope: 'new scope'});
});

test('a double click does not change the question', async () => {
    const page = await open('Trash', 0, 5, ['a1']);
    page.js.openEmptyTrash();
    page.js.openEmptyTrash();
    const [first] = page.requests.splice(0, 1);
    assert.strictEqual(page.requests.length, 0, 'the popup could open again after Cancel');
    await page.succeed(first, {total: 5, scope: 'five'});
    assert.ok(page.isOpen('#emptyTrashDialog'));
    assert.strictEqual(page.text('#emptyTrashText'), 'All 5 mails in the trash of alice@example.com will be deleted forever, on all pages.');
    page.js.emptyTrash();
    next(page, 'emptyTrash', {mailbox: 'alice@example.com', scope: 'five'}); // the server refuses it
});

test('the popup does not open too late or for nothing', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    page.js.openEmptyTrash();
    const late = page.requests.shift();
    page.js.updateMailList('Inbox', 0);
    page.js.updateMailList('Trash', 0);
    await page.succeed(late, {total: 1, scope: 'scope'});
    assert.ok(!page.isOpen('#emptyTrashDialog'), 'another folder was opened meanwhile');
    page.requests.length = 0;
    await ask(page, 1);
    assert.ok(page.isOpen('#emptyTrashDialog'));

    const empty = await open('Trash', 0, 1, ['a1']);
    await ask(empty, 0);
    assert.ok(!empty.isOpen('#emptyTrashDialog'));
    assert.strictEqual(empty.disabled('#emptyTrashButton'), true);
    await empty.answer('Trash', 0, 0, []);

    const broken = await open('Trash', 0, 1, ['a1']);
    broken.js.openEmptyTrash();
    await broken.fail(broken.requests.shift());
    assert.ok(!broken.isOpen('#emptyTrashDialog'));
    assert.deepStrictEqual(broken.toasts, [{severity: 3, message: 'Unable to empty the trash: failed'}]);
    broken.js.updateMailList('Trash', 0);
    await broken.fail(broken.requests.shift());
    await ask(broken, 1);
    assert.ok(broken.isOpen('#emptyTrashDialog'), 'the button works without the list');
    broken.js.closeEmptyTrash();
    await ask(broken, 0);
    await broken.answer('Trash', 0, 0, []);
});

test('empty trash is done in part', async () => {
    const page = await open('Trash', 0, 3, ['a1', 'a2', 'a3']);
    page.location.hash = '#Trash0/a1';
    await page.succeed(await emptyTrash(page), {deleted: 2, incomplete: true, filesLeft: 1});
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: '2 mails deleted. Unable to delete the others. Unable to remove 1 attachment from the server yet'}]);
    assert.strictEqual(page.location.hash, 'Trash0', 'the opened mail may be gone');
    await page.answer('Trash', 0, 1, ['a3']); // and nothing reads it: that would mark it as read

    const other = await open('Trash', 0, 3, ['a1', 'a2']);
    other.location.hash = '#Trash0/a1';
    await other.fail(await emptyTrash(other));
    assert.strictEqual(other.location.hash, 'Trash0', 'it may be restored');
    await other.answer('Trash', 0, 1, ['a2']);
    assert.strictEqual(other.requests.length, 0);
});

test('a mail that was restored elsewhere is not deleted', async () => {
    const page = await open('Trash', 0, 2, ['a1', 'a2']);
    page.location.hash = '#Trash0/a1';
    page.js.removeMail('a1');
    await page.fail(page.take('deleteMail', ['a1'])[0], {code: 'FAILED_PRECONDITION', reason: 'TRASH_CHANGED', text: 'it was not deleted'});
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to remove mail: it was not deleted'}]);
    assert.strictEqual(page.location.hash, 'Trash0');
    await page.answer('Trash', 0, 1, ['a2']);
    assert.deepStrictEqual(page.rows(), ['a2']);
});

test('attachments are left', async () => {
    const page = await open('Trash', 0, 3, ['a1']);
    page.location.hash = '#Trash0/a1';
    await page.succeed(await emptyTrash(page), {deleted: 3, incomplete: false, filesLeft: 2});
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: '3 mails deleted. Unable to remove 2 attachments from the server yet'}]);
    assert.strictEqual(page.location.hash, 'Trash0');
});

test('a mail that is loading does not open after it was deleted', async () => {
    for (const listFails of [false, true]) {
        const page = await open('Trash', 0, 1, ['a1']);
        page.realDetails();
        const emptying = await emptyTrash(page, 1);
        page.location.hash = '#Trash0/a1';
        page.js.onHashChanged();
        const loading = next(page, 'getMail', {id: 'a1'});
        if (listFails) {
            page.js.updateMailList('Trash', 0);
            await page.fail(page.requests.shift());
        }
        await page.succeed(emptying, {deleted: 1});
        assert.strictEqual(page.location.hash, 'Trash0');
        await page.succeed(loading, {mail: mail('a1')}); // before the event of the address
        assert.strictEqual(page.js.currentMail, '');
        assert.strictEqual(page.children('#mailDetails').length, 0);
    }
});

test('a mail that was closed or replaced while it was loading', async () => {
    const page = await open('Inbox', 0, 2, ['a1', 'a2']);
    page.realDetails();
    const show = hash => { page.location.hash = hash; page.js.onHashChanged(); };
    show('#Inbox0/a1');
    const first = next(page, 'getMail', {id: 'a1'});
    show('#Inbox0');
    await page.succeed(first, {mail: mail('a1')});
    assert.strictEqual(page.children('#mailDetails').length, 0, 'it was closed');
    assert.ok(page.hasClass('#maila1', 'read'), 'the server has marked it as read');

    show('#Inbox0/a1');
    const slow = next(page, 'getMail', {id: 'a1'});
    show('#Inbox0/a2');
    await page.succeed(next(page, 'getMail', {id: 'a2'}), {mail: mail('a2')});
    await page.fail(slow);
    assert.deepStrictEqual(page.children('#mailDetails'), [{details: 'a2'}]);
    assert.deepStrictEqual(page.toasts, []);
});

test('an address that can send', async () => {
    const page = await start('/m/0', ['alice@example.com', 'info@example.com'], ['info@example.com']);
    assert.strictEqual(page.js.canSend, true);
    assert.ok(!page.disabled('#mailNewButton'));
    const other = await start('/m/1', ['alice@example.com', 'info@example.com'], ['info@example.com']);
    assert.strictEqual(other.js.canSend, false);
    assert.strictEqual(other.disabled('#mailNewButton'), true);
    assert.match(other.state('#mailNewButton').attr.title, /can't send mail/);
});

test('the form of an address that only receives', () => {
    const page = load('#Inbox0');
    page.realMailNew();
    page.js.canSend = false;
    page.js.setMailNewVisible(true);
    assert.strictEqual(page.state('#mailNewNote').prop.hidden, false);
    assert.strictEqual(page.disabled('#sendButton'), true);
    page.val('#toEmailField', 'bob@example.net');
    page.js.checkSendDisabled();
    assert.strictEqual(page.disabled('#sendButton'), true);
    page.js.canSend = true;
    page.js.setMailNewVisible(true);
    assert.strictEqual(page.state('#mailNewNote').prop.hidden, true);
    page.val('#toEmailField', 'bob@example.net');
    page.js.checkSendDisabled();
    assert.strictEqual(page.disabled('#sendButton'), false);
});

test('a reply of an address that only receives', () => {
    const page = load('#Inbox2/a1');
    page.realMailNew();
    page.js.canSend = false;
    page.js.replyToMail(opened(), false);
    page.js.onHashChanged();
    assert.strictEqual(page.state('#mailNewNote').prop.hidden, false);
    assert.strictEqual(page.disabled('#sendButton'), true);
});

test('buttons for a new mail', () => {
    const page = load('#Inbox0');
    const button = page.js.$('#replyButton').attr('title', 'Reply');
    page.js.canSend = true;
    assert.strictEqual(page.js.sendingButton(button), button);
    assert.strictEqual(page.state('#replyButton').attr.title, 'Reply');
    assert.ok(!page.disabled('#replyButton'));
    page.js.canSend = false;
    assert.strictEqual(page.js.sendingButton(button), button);
    assert.strictEqual(page.state('#replyButton').attr.title, "This address can't send mail. You can turn it on in the settings.");
    assert.strictEqual(page.disabled('#replyButton'), true);
});

// show opens an address like the browser.
const show = (page, hash) => { page.location.hash = hash; page.js.onHashChanged(); };

// found answers the oldest request, which has to be for this search.
const found = async (page, folder, number, text, all, total, ids, headersOnly) => {
    const request = next(page, 'listMails', {mailbox: 'alice@example.com', folder: folder, page: number, search: text, allFolders: all});
    await page.succeed(request, {mails: ids.map(mail), total: total, pageSize: 50, headersOnly: headersOnly || false});
};

test('addresses with a search', () => {
    const page = load();
    const addresses = [
        ['#Inbox', 'Inbox', 0, null, false, ''],
        ['#Inbox2/a1', 'Inbox', 2, null, false, 'a1'],
        ['#Inbox2/mailNew', 'Inbox', 2, null, false, 'mailNew'],
        ['#Trash1?q=a%20b/a1', 'Trash', 1, 'a b', false, 'a1'],
        ['#Inbox0?all=a%2Fb%3Fc/mailNew', 'Inbox', 0, 'a/b?c', true, 'mailNew'],
        ['#Inbox0?q=%', 'Inbox', 0, null, false, ''],
        ['#Inbox0?q=%20', 'Inbox', 0, null, false, ''],
        ['#Inbox99999999999', 'Inbox', 0, null, false, ''],
    ];
    for (const [hash, folder, number, text, all, mail] of addresses) {
        const address = page.js.parseAddress(hash);
        assert.strictEqual(address.folder, folder);
        assert.strictEqual(address.page, number);
        assert.strictEqual(address.search && address.search.text, text);
        assert.strictEqual(Boolean(address.search && address.search.all), all);
        assert.strictEqual(address.mail, mail);
    }
    assert.strictEqual(page.js.parseAddress(''), null);
    assert.strictEqual(page.js.parseAddress('#5'), null);

    for (const text of ['a b', 'a/b?c#d', '100%', 'Привет', "don't"]) {
        for (const all of [false, true]) {
            const address = page.js.parseAddress('#' + page.js.listAddress('Sent', 3, {text: text, all: all}));
            assert.strictEqual(address.folder, 'Sent');
            assert.strictEqual(address.page, 3);
            assert.strictEqual(address.search.text, text);
            assert.strictEqual(address.search.all, all);
        }
    }
    assert.strictEqual(page.js.listAddress('Sent', 3, null), 'Sent3');
});

test('start and end of a search', async () => {
    const page = await open('Inbox', 1, 120, ['a1']);
    page.location.hash = '#Inbox1';
    page.js.startSearch();
    assert.strictEqual(page.requests.length, 0);
    assert.strictEqual(page.location.hash, '#Inbox1');
    page.val('#searchScope', 'all');
    page.js.startSearch();
    assert.strictEqual(page.requests.length, 0);
    assert.strictEqual(page.location.hash, '#Inbox1');

    page.val('#searchText', ' anna ');
    page.js.startSearch();
    assert.strictEqual(page.location.hash, '#Inbox0?all=anna');
    show(page, '#Inbox0?all=anna');
    await found(page, 'Inbox', 0, 'anna', true, 1, ['b1'], true);
    assert.deepStrictEqual(page.rows(), ['b1']);
    assert.deepStrictEqual(page.drawn.at(-1), {search: {text: 'anna', all: true}, headersOnly: true});
    assert.strictEqual(page.val('#searchText'), 'anna');
    assert.strictEqual(page.val('#searchScope'), 'all');
    assert.strictEqual(page.hasClass('#search', 'active'), true);

    page.js.startSearch();
    assert.strictEqual(page.location.hash, '#Inbox0?all=anna');
    await found(page, 'Inbox', 0, 'anna', true, 1, ['b1'], true);
    page.js.clearSearch();
    assert.strictEqual(page.location.hash, '#Inbox0');
    assert.strictEqual(page.state('#searchText').focused, true);
    show(page, '#Inbox0');
    await page.answer('Inbox', 0, 120, ['a1']);
    assert.strictEqual(page.val('#searchText'), '');
    assert.strictEqual(page.val('#searchScope'), 'q');
    assert.strictEqual(page.hasClass('#search', 'active'), false);
    assert.strictEqual(page.drawn.at(-1).search, null);
});

test('the address of a search stays', async () => {
    const page = load('#Sent1?q=x');
    page.js.onHashChanged();
    await found(page, 'Sent', 1, 'x', false, 120, ['a1']);
    const address = () => page.location.hash.replace(/^#/, '');
    page.js.nextPage();
    assert.strictEqual(address(), 'Sent2?q=x');
    page.js.prevPage();
    assert.strictEqual(address(), 'Sent0?q=x');
    page.js.mailOpen('a1');
    assert.strictEqual(address(), 'Sent1?q=x/a1');
    page.js.mailNew();
    assert.strictEqual(address(), 'Sent1?q=x/mailNew');
    page.location.hash = '#Sent1?q=x/a1';
    page.js.closeDetails();
    assert.strictEqual(address(), 'Sent1?q=x');
    page.location.hash = '#Sent1?q=x/mailNew';
    page.js.closeMailNew();
    assert.strictEqual(address(), 'Sent1?q=x');
    for (const close of [page.js.closeDetails, page.js.closeMailNew]) { // another list is still loading
        page.location.hash = '#Inbox2?all=y/a1';
        close();
        assert.strictEqual(address(), 'Inbox2?all=y');
    }
    page.js.openFolder('Sent');
    assert.strictEqual(address(), 'Sent');
});

async function searched(hash, total, ids) {
    const page = load(hash);
    page.js.onHashChanged();
    const address = page.js.parseAddress(hash);
    await found(page, address.folder, address.page, address.search.text, address.search.all, total, ids);
    return page;
}

test('Back to a page that the search does not have', async () => {
    const page = await searched('#Inbox0?q=x', 1, ['a1']);
    show(page, '#Inbox3');
    await page.answer('Inbox', 3, 200, ['b1']);
    assert.strictEqual(page.pager(), '4/4');
});

test('only the newest search counts', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    show(page, '#Inbox0?q=x');
    const old = page.requests.shift();
    show(page, '#Inbox0?q=y');
    assert.strictEqual(old.options.signal.aborted, true);
    await page.succeed(old, {mails: [mail('b1')], total: 1, pageSize: 50});
    assert.deepStrictEqual(page.rows(), ['a1']);
    await found(page, 'Inbox', 0, 'y', false, 1, ['c1']);
    assert.deepStrictEqual(page.rows(), ['c1']);
});

test('results of all mails are not in the trash', async () => {
    const page = await searched('#Trash0?all=x', 2, ['a1', 'a2']);
    assert.strictEqual(page.hasClass('#main', 'trash'), false);
    page.js.removeMail('a1');
    await page.succeed(page.take('updateMail', ['a1'], {trash: true})[0]);
    await found(page, 'Trash', 0, 'x', true, 1, ['a2']);
});

test('a filter of the trash', async () => {
    const page = await searched('#Trash0?q=x', 1, ['a1']);
    assert.strictEqual(page.hasClass('#main', 'trash'), true);
    page.js.removeMail('a1');
    await page.succeed(page.take('deleteMail', ['a1'])[0]);
    await found(page, 'Trash', 0, 'x', false, 0, []);
});

test('new mails during a search', async () => {
    const page = await searched('#Inbox0?all=x', 1, ['a1']);
    page.js.showNewMail(mail('b1'));
    assert.deepStrictEqual(page.rows(), ['a1']);
    page.js.showNewMail({id: 'a1', folder: 'Sent'});
    assert.deepStrictEqual(page.rows(), ['a1']);
    assert.deepStrictEqual(page.rowFolders, [true]);

    const filter = await searched('#Inbox0?q=x', 1, ['a1']);
    filter.js.showNewMail(mail('b1'));
    filter.js.showNewMail(mail('a1'));
    assert.deepStrictEqual(filter.rows(), ['a1']);
    assert.deepStrictEqual(filter.rowFolders, [false]);
});

test('the total of the trash during a search', async () => {
    const page = await searched('#Trash0?q=x', 1, ['a1']);
    assert.strictEqual(page.js.trashTotal, 0);
    page.js.loadFolders();
    await page.succeed(page.requests.shift(), {folders: [{folder: 'Trash', total: 5, unread: 0}]});
    assert.strictEqual(page.js.trashTotal, 5);
    page.js.updateMailList('Trash', 0);
    await found(page, 'Trash', 0, 'x', false, 0, []);
    assert.strictEqual(page.js.trashTotal, 5);
    assert.strictEqual(page.disabled('#emptyTrashButton'), false);
    page.js.openEmptyTrash();
    await page.succeed(page.requests.shift(), {total: 5, scope: 's'});
    assert.match(page.text('#emptyTrashText'), /also those that the search doesn't show\.$/);

    const other = await searched('#Trash0?q=x', 1, ['a1']);
    other.js.openEmptyTrash();
    await other.succeed(other.requests.shift(), {total: 1, scope: 's'});
    assert.match(other.text('#emptyTrashText'), /also if the search doesn't show it\.$/);
});

test('the question for the trash is forgotten', async () => {
    const page = await open('Trash', 0, 1, ['a1']);
    page.js.openEmptyTrash();
    const question = page.requests.shift();
    show(page, '#Trash0?all=x');
    await page.succeed(question, {total: 1, scope: 's'});
    assert.strictEqual(page.isOpen('#emptyTrashDialog'), false);
});

test('a search fails', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    page.js.addToSelectionList('a1');
    show(page, '#Inbox0?q=x');
    await page.fail(page.requests.shift());
    assert.strictEqual(page.text('#mailList'), 'Unable to search: failed');
    assert.strictEqual(page.js.selectionList.length, 0);
});

test('the mail of a search in the trash', () => {
    const page = load('#Trash0?q=x/a1');
    assert.strictEqual(page.js.openedTrashMail(), 'a1');
    for (const hash of ['#Trash0?all=x/a1', '#Inbox0/a1', '#Trash0/mailNew']) {
        show(page, hash);
        assert.strictEqual(page.js.openedTrashMail(), '');
    }
});

test('the same text in this folder and in all mails', async () => {
    const page = await searched('#Inbox0?q=x', 1, ['a1']);
    show(page, '#Inbox0?all=x');
    await found(page, 'Inbox', 0, 'x', true, 2, ['a1', 'b1']);
    assert.deepStrictEqual(page.rows(), ['a1', 'b1']);
    assert.strictEqual(page.val('#searchScope'), 'all');
    show(page, '#Inbox0?q=x');
    await found(page, 'Inbox', 0, 'x', false, 1, ['a1']);
    assert.deepStrictEqual(page.rows(), ['a1']);
    assert.strictEqual(page.val('#searchScope'), 'q');
});

test('an empty field ends the search', async () => {
    const page = await searched('#Inbox0?q=x', 1, ['a1']);
    page.val('#searchText', '  ');
    page.js.startSearch();
    assert.strictEqual(page.location.hash, '#Inbox0');
    show(page, '#Inbox0');
    await page.answer('Inbox', 0, 1, ['a1']);

    page.val('#searchText', ' ');
    page.state('#searchText').focused = false;
    page.js.clearSearch();
    assert.strictEqual(page.val('#searchText'), '');
    assert.strictEqual(page.state('#searchText').focused, true);
    assert.strictEqual(page.location.hash, '#Inbox0');
    assert.strictEqual(page.requests.length, 0);
});

test('a search in a folder that is still loading', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    show(page, '#Sent0');
    page.val('#searchText', 'x');
    page.js.startSearch();
    assert.strictEqual(page.location.hash, '#Sent0?q=x');
});

test('text and choice stay until a search ends', async () => {
    const page = await open('Inbox', 0, 1, ['a1']);
    page.val('#searchText', 'anna');
    page.val('#searchScope', 'all');
    show(page, '#Sent0');
    await page.answer('Sent', 0, 1, ['b1']);
    assert.strictEqual(page.val('#searchText'), 'anna');
    assert.strictEqual(page.val('#searchScope'), 'all');
    assert.strictEqual(page.hasClass('#search', 'active'), false);
});

test('the form does not load the page again', async () => {
    const page = await start('/m/0', ['alice@example.com']); // at #Inbox0
    page.val('#searchText', 'x');
    let prevented = 0;
    page.state('#search').events.submit({preventDefault: () => { prevented++; }});
    assert.strictEqual(prevented, 1);
    assert.strictEqual(page.location.hash, '#Inbox0?q=x');
});

test('the trash changes during a search', async () => {
    for (const all of [true, false]) {
        const page = await open('Trash', 0, 3, ['a1']);
        const emptying = await emptyTrash(page);
        show(page, all ? '#Trash0?all=x' : '#Trash0?q=x');
        const search = page.requests.at(-1);
        await page.succeed(emptying, {deleted: 3});
        assert.strictEqual(search.options.signal.aborted, !all, 'only the trash is loaded again');
        assert.strictEqual(page.requests.length, all ? 1 : 2);
    }

    const page = await open('Trash', 0, 1, ['a1']);
    page.js.removeMail('a1');
    const removal = page.take('deleteMail', ['a1'])[0];
    show(page, '#Trash0?all=x');
    const search = page.requests.at(-1);
    await page.fail(removal, {code: 'FAILED_PRECONDITION', reason: 'TRASH_CHANGED', text: 'it was not deleted'});
    assert.strictEqual(search.options.signal.aborted, false, 'a restored mail does not matter either');
});
