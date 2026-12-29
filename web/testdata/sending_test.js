// Tests of ../js/sending.js with small fakes of jQuery and api.js: node --test sending_test.js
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

function element() {
    const self = {
        content: '', children: [], handlers: {},
        html: () => { throw new Error('html() with data'); },
        text: value => { if (value === undefined) return self.content; self.content = value; return self; },
        prop: () => self,
        append: child => { if (typeof child == 'string') throw new Error('append() with HTML'); self.children.push(child); return self; },
        empty: () => { self.children = []; return self; },
        on: (name, handler) => { self.handlers[name] = handler; return self; },
    };
    self[0] = self;
    return self;
}

function load() {
    const elements = {}, requests = [], toasts = [], buttonProps = [], markup = [];
    const buttons = element();
    buttons.prop = (name, value) => { buttonProps.push([name, value]); return buttons; };
    const $ = selector => {
        if (selector == '#sendingMailboxes button') return buttons;
        if (selector.startsWith('#')) return elements[selector] = elements[selector] || element();
        markup.push(selector);
        return element();
    };
    const api = {failure: error => error, mail: {}, settings: {}};
    for (const [object, name] of [[api.mail, 'getAccount'], [api.settings, 'setSending']]) {
        object[name] = request => new Promise((resolve, reject) => {
            requests.push({name: name, request: {...request}, resolve: resolve, reject: reject});
        });
    }
    const context = vm.createContext({$: $, api: api, Severity: {Normal: 1, Critical: 3}, showToast: (severity, message) => toasts.push({severity: severity, message: message})});
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/sending.js'), 'utf8'), context);
    context.initSending();
    const page = {
        $: $, load: context.loadSending, requests: requests, toasts: toasts, buttonProps: buttonProps, markup: markup,
        succeed: async (request, answer) => { request.resolve(answer); await settle(); },
        fail: async (request, error) => { request.reject(error); await settle(); },
        rows: () => $('#sendingMailboxes').children.map(row => row.children.map(child => child.content)),
        press: address => {
            const row = $('#sendingMailboxes').children.find(row => row.children[0].content == address);
            row.children.find(child => child.handlers.click).handlers.click();
        },
    };
    return page;
}

test('rows and buttons', async () => {
    for (const address of ['a@example.com', '"<b>x</b>@example.com']) {
        const page = load();
        const mailboxes = [address, 'b@example.com'];
        await page.succeed(page.requests[0], {mailboxes: mailboxes, receiveOnly: ['b@example.com']});
        assert.deepStrictEqual(page.rows(), [
            [address, 'Can send', 'Turn off'],
            ['b@example.com', 'Only receives', 'Turn on'],
        ]);
        assert.ok(page.markup.length > 0 && !page.markup.some(html => html.includes('example.com')));
        assert.strictEqual(page.$('#sendingNote').content, '');
    }
});

test('turning off and on', async () => {
    const page = load();
    await page.succeed(page.requests[0], {mailboxes: ['a@example.com'], receiveOnly: []});
    page.press('a@example.com');
    assert.deepStrictEqual(page.requests.at(-1).request, {mailbox: 'a@example.com', on: false});
    await page.succeed(page.requests.at(-1));
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: 'a@example.com only receives mail now'}]);
    assert.strictEqual(page.requests.at(-1).name, 'getAccount');
    await page.succeed(page.requests.at(-1), {mailboxes: ['a@example.com'], receiveOnly: ['a@example.com']});
    assert.deepStrictEqual(page.rows(), [['a@example.com', 'Only receives', 'Turn on']]);
    page.press('a@example.com');
    assert.deepStrictEqual(page.requests.at(-1).request, {mailbox: 'a@example.com', on: true});
    await page.succeed(page.requests.at(-1));
    assert.deepStrictEqual(page.toasts.at(-1), {severity: 1, message: 'a@example.com can send mail'});
});

test('one change at a time', async () => {
    const page = load();
    const answer = {mailboxes: ['a@example.com', 'b@example.com'], receiveOnly: []};
    await page.succeed(page.requests[0], answer);
    page.press('a@example.com');
    page.press('b@example.com');
    assert.strictEqual(page.requests.filter(request => request.name == 'setSending').length, 1);
    assert.deepStrictEqual(page.buttonProps, [['disabled', true]]);
    await page.succeed(page.requests.at(-1));
    page.press('b@example.com'); // the state isn't loaded again yet
    assert.strictEqual(page.requests.filter(request => request.name == 'setSending').length, 1);
    await page.succeed(page.requests.at(-1), answer);
    page.press('b@example.com');
    assert.strictEqual(page.requests.filter(request => request.name == 'setSending').length, 2);
    assert.deepStrictEqual(page.requests.at(-1).request, {mailbox: 'b@example.com', on: false});
});

test('a failure', async () => {
    const page = load();
    const answer = {mailboxes: ['a@example.com'], receiveOnly: []};
    await page.succeed(page.requests[0], answer);
    page.press('a@example.com');
    await page.fail(page.requests.at(-1), {text: 'failed'});
    assert.deepStrictEqual(page.toasts, [{severity: 3, message: 'Unable to change a@example.com: failed'}]);
    assert.strictEqual(page.requests.at(-1).name, 'getAccount');
    await page.succeed(page.requests.at(-1), answer);
    page.press('a@example.com');
    assert.strictEqual(page.requests.filter(request => request.name == 'setSending').length, 2);
});

test('the state can not be read', async () => {
    const page = load();
    await page.fail(page.requests[0], {text: 'failed'});
    assert.match(page.$('#sendingNote').content, /Reload the page/);
    assert.deepStrictEqual(page.rows(), []);
});

test('the state can not be read after a change', async () => {
    const page = load();
    const answer = {mailboxes: ['a@example.com'], receiveOnly: []};
    await page.succeed(page.requests[0], answer);
    page.press('a@example.com');
    await page.succeed(page.requests.at(-1));
    await page.fail(page.requests.at(-1), {text: 'failed'});
    assert.deepStrictEqual(page.rows(), []);
    assert.match(page.$('#sendingNote').content, /Reload the page/);
    page.load();
    await page.succeed(page.requests.at(-1), answer);
    assert.strictEqual(page.$('#sendingNote').content, '');
    page.press('a@example.com');
    assert.strictEqual(page.requests.filter(request => request.name == 'setSending').length, 2);
});
