// Tests of ../js/encryption.js with small fakes of jQuery and api.js: node --test encryption_test.js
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
const failure = (code, reason) => ({code: code, reason: reason || '', text: 'text'});

function element() {
    const self = {
        content: '', children: [], handlers: {}, shown: true, open: false, value: '', props: {}, focused: false,
        text: value => { if (value === undefined) return self.content; self.content = value; return self; },
        val: value => { if (value === undefined) return self.value; self.value = value; return self; },
        prop: (name, value) => { self.props[name] = value; return self; },
        append: child => { self.children.push(child); return self; },
        empty: () => { self.children = []; return self; },
        toggle: shown => { self.shown = shown; return self; },
        on: (name, handler) => { self.handlers[name] = handler; return self; },
        trigger: name => { if (name == 'focus') self.focused = true; return self; },
        showModal: () => { self.open = true; },
        close: () => { self.open = false; if (self.handlers.close) self.handlers.close(); },
    };
    self[0] = self;
    return self;
}

function load() {
    const elements = {}, requests = [], timers = [], toasts = [];
    const $ = selector => selector.startsWith('#') ? elements[selector] = elements[selector] || element() : element();
    const api = {background: {background: true}, failure: error => error, settings: {}};
    for (const name of ['getEncryption', 'setEncryption', 'createRecoveryKey', 'unlockKeys']) {
        api.settings[name] = (request, options) => new Promise((resolve, reject) => {
            requests.push({name: name, request: {...request}, options: options, resolve: resolve, reject: reject});
        });
    }
    const context = vm.createContext({$: $, api: api, Severity: {Normal: 1, Critical: 3}, showToast: (severity, message) => toasts.push({severity: severity, message: message}), setTimeout: callback => timers.push(callback), clearTimeout: () => {}});
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/encryption.js'), 'utf8'), context);
    context.initEncryption();
    const page = {
        $: $, requests: requests, timers: timers, toasts: toasts,
        succeed: async (request, answer) => { request.resolve(answer); await settle(); },
        fail: async (request, error) => { request.reject(error); await settle(); },
        answer: async state => {
            assert.strictEqual(requests.at(-1).name, 'getEncryption');
            await page.succeed(requests.at(-1), Object.assign({allowed: true, locked: false}, state));
        },
        rows: () => $('#encryptionMailboxes').children.map(row => row.children.map(child => child.content)),
        press: name => {
            const all = $('#encryptionMailboxes').children.flatMap(row => row.children);
            all.find(child => child.content == name).handlers.click();
        },
        popup: () => $('#encryptionText').children.map(p => p.content).join('\n'),
        submit: () => $('#encryptionForm').handlers.submit({preventDefault: () => {}}),
    };
    return page;
}

const mailbox = fields => Object.assign({mailbox: 'a@example.com', state: 'off', total: 340, remaining: 0, failed: 0, waiting: false}, fields);

test('states and buttons', async () => {
    for (const [fields, state, want] of [
        [{}, {}, ['Off', 'Turn on']],
        [{state: 'on'}, {}, ['On', 'Turn off']],
        [{state: 'sealing', remaining: 12}, {}, ['Encrypting, 12 of 340 mails left', 'Turn off']],
        [{state: 'opening', remaining: 12}, {}, ['Decrypting, 12 of 340 mails left', 'Turn on']],
        [{state: 'sealing', remaining: 2, failed: 2}, {}, ['Not everything is encrypted, 2 of 340 mails left', 'Try again', 'Turn off']],
        [{state: 'opening', remaining: 2, failed: 2}, {}, ['Not everything is decrypted, 2 of 340 mails left', 'Try again', 'Turn on']],
        [{state: 'opening', remaining: 2, waiting: true}, {locked: true}, ['Off, but 2 mails stay encrypted until the recovery key is entered']],
        [{}, {allowed: false}, ['Off']],
        [{state: 'on'}, {allowed: false}, ['On', 'Turn off']],
        [{state: 'on'}, {locked: true}, ['On', 'Turn off']],
    ]) {
        const page = load();
        await page.answer(Object.assign({mailboxes: [mailbox(fields)]}, state));
        assert.deepStrictEqual(page.rows(), [['a@example.com', ...want]]);
        const running = /^(En|De)crypting/.test(want[0]);
        assert.strictEqual(page.timers.length, running ? 1 : 0, want[0]);
        const note = state.locked ? /Enter your recovery key/ : state.allowed === false ? /administrator/ : /^$/;
        assert.match(page.$('#encryptionNote').content, note);
        assert.strictEqual(page.$('#encryptionUnlock').shown, !!state.locked);
        assert.strictEqual(page.$('#encryptionRecovery').shown, (fields.state || 'off') != 'off' && !state.locked);
    }
});

test('it asks again while something is converted', async () => {
    const page = load();
    await page.answer({mailboxes: [mailbox({state: 'sealing', remaining: 1})]});
    assert.strictEqual(page.requests[0].options, undefined);
    page.timers[0]();
    assert.strictEqual(page.requests.length, 2);
    assert.strictEqual(page.requests[1].options.background, true, 'nobody asked for it');
    await page.answer({mailboxes: [mailbox({state: 'on'})]});
    assert.strictEqual(page.timers.length, 1);
    assert.strictEqual(page.rows()[0][1], 'On');
});

test('turning on explains, asks and shows the recovery key once', async () => {
    const page = load();
    await page.answer({mailboxes: [mailbox()]});
    page.press('Turn on');
    assert.ok(page.$('#encryptionDialog').open);
    assert.ok(page.$('#encryptionCancel').focused);
    assert.ok(!page.$('#encryptionConfirm').focused);
    assert.match(page.$('#encryptionTitle').content, /a@example\.com/);
    for (const part of [/340 mails/, /recovery key, they are lost forever/, /administrator/, /subject/, /names of attachments/, /Old backups/, /traces/, /takes a while/]) {
        assert.match(page.popup(), part);
    }
    assert.strictEqual(page.requests.length, 1, 'nothing may be sent before the confirmation');
    page.$('#encryptionPassword').value = 'secret';
    page.submit();
    page.submit();
    assert.strictEqual(page.requests.length, 2, 'sent twice');
    const request = page.requests[1];
    assert.strictEqual(request.name, 'setEncryption');
    assert.deepStrictEqual(request.request, {password: 'secret', mailbox: 'a@example.com', on: true});
    await page.succeed(request, {recoveryKey: 'ABCD-EFGH'});
    assert.ok(!page.$('#encryptionDialog').open);
    assert.strictEqual(page.$('#encryptionPassword').value, '');
    assert.ok(page.$('#recoveryDialog').open);
    assert.strictEqual(page.$('#recoveryKey').content, 'ABCD-EFGH');
    let prevented = false;
    page.$('#recoveryDialog').handlers.cancel({preventDefault: () => { prevented = true; }});
    assert.ok(prevented, 'Escape closes the recovery key');
    page.$('#recoveryDialog').close();
    assert.ok(page.$('#recoveryDialog').open, 'the second Escape closes the recovery key');
    assert.strictEqual(page.$('#recoveryKey').content, 'ABCD-EFGH');
    assert.deepStrictEqual(page.toasts, [], 'the popup would hide it');
    page.$('#recoveryStored').handlers.click();
    assert.ok(!page.$('#recoveryDialog').open);
    assert.strictEqual(page.$('#recoveryKey').content, '');
    assert.strictEqual(page.requests.length, 3, 'the state is loaded again');
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: 'Encryption turned on for a@example.com'}]);
    page.$('#recoveryStored').handlers.click();
    assert.strictEqual(page.toasts.length, 1);
});

test('cancel changes nothing', async () => {
    const page = load();
    await page.answer({mailboxes: [mailbox({state: 'on'})]});
    page.press('Turn off');
    assert.match(page.popup(), /readable for everybody who gets the database/);
    assert.doesNotMatch(page.popup(), /locked/);
    page.$('#encryptionCancel').handlers.click();
    assert.ok(!page.$('#encryptionDialog').open);
    assert.strictEqual(page.requests.length, 1);
});

test('turning off with locked keys warns', async () => {
    const page = load();
    await page.answer({locked: true, mailboxes: [mailbox({state: 'on'})]});
    page.press('Turn off');
    assert.match(page.popup(), /stay unreadable until you enter your recovery key/);
    page.submit();
    await page.succeed(page.requests.at(-1), {recoveryKey: ''});
    assert.deepStrictEqual(page.toasts, []);
});

test('errors stay in the popup', async () => {
    const page = load();
    await page.answer({locked: true, mailboxes: [mailbox({state: 'on'})]});
    page.$('#encryptionUnlock').handlers.click();
    assert.ok(page.$('#encryptionRecoveryKeyField').shown);
    page.$('#encryptionRecoveryKey').value = 'x';
    page.$('#encryptionPassword').value = 'secret';
    for (const [error, message] of [
        [failure('INVALID_ARGUMENT', 'WRONG_RECOVERY_KEY'), /recovery key is wrong/],
        [failure('PERMISSION_DENIED', 'WRONG_PASSWORD'), /password is wrong/],
        [failure('PERMISSION_DENIED', 'ENCRYPTION_FORBIDDEN'), /administrator/],
        [failure('FAILED_PRECONDITION', 'KEYS_LOCKED'), /Reload/],
        [failure('FAILED_PRECONDITION', 'ACCOUNT_CHANGED'), /Reload/],
        [failure('INTERNAL'), /try again/],
        [failure('UNAVAILABLE'), /doesn't answer/],
    ]) {
        page.submit();
        assert.strictEqual(page.requests.at(-1).name, 'unlockKeys');
        assert.deepStrictEqual(page.requests.at(-1).request, {password: 'secret', recoveryKey: 'x'});
        await page.fail(page.requests.at(-1), error);
        assert.ok(page.$('#encryptionDialog').open);
        assert.match(page.$('#encryptionError').content, message);
    }
});

test('trying again keeps the direction', async () => {
    for (const [state, on] of [['sealing', true], ['opening', false]]) {
        const page = load();
        await page.answer({mailboxes: [mailbox({state: state, remaining: 1, failed: 1})]});
        page.press('Try again');
        page.submit();
        assert.strictEqual(page.requests.at(-1).name, 'setEncryption');
        assert.strictEqual(page.requests.at(-1).request.on, on);
        assert.ok(!page.$('#encryptionRecoveryKeyField').shown);
        await page.succeed(page.requests.at(-1), {recoveryKey: ''});
        assert.deepStrictEqual(page.toasts, []);
    }
});

test('a new recovery key', async () => {
    const page = load();
    await page.answer({mailboxes: [mailbox({state: 'on'})]});
    page.$('#encryptionRecovery').handlers.click();
    assert.match(page.popup(), /old recovery key/);
    page.$('#encryptionPassword').value = 'secret';
    page.submit();
    assert.strictEqual(page.requests.at(-1).name, 'createRecoveryKey');
    assert.deepStrictEqual(page.requests.at(-1).request, {password: 'secret'});
    await page.succeed(page.requests.at(-1), {recoveryKey: 'ABCD-EFGH'});
    assert.strictEqual(page.$('#recoveryKey').content, 'ABCD-EFGH');
    page.$('#recoveryStored').handlers.click();
    assert.deepStrictEqual(page.toasts, []);
});

test('the state can not be read', async () => {
    const page = load();
    await page.fail(page.requests[0], failure('INTERNAL'));
    assert.match(page.$('#encryptionNote').content, /Reload the page/);
    assert.strictEqual(page.timers.length, 0);
});

test('a second mailbox has no recovery key of its own', async () => {
    const page = load();
    await page.answer({mailboxes: [mailbox()]});
    page.press('Turn on');
    page.submit();
    await page.fail(page.requests.at(-1), failure('INVALID_ARGUMENT'));
    assert.match(page.$('#encryptionError').content, /can't be changed/);
    assert.deepStrictEqual(page.toasts, []);
    page.submit();
    await page.succeed(page.requests.at(-1), {recoveryKey: ''});
    assert.ok(!page.$('#recoveryDialog').open);
    assert.ok(!page.$('#encryptionDialog').open);
    assert.deepStrictEqual(page.toasts, [{severity: 1, message: 'Encryption turned on for a@example.com'}]);
});

// Unlocking has no recovery key in its answer.
test('unlocking', async () => {
    const page = load();
    await page.answer({locked: true, mailboxes: [mailbox({state: 'on'})]});
    page.$('#encryptionUnlock').handlers.click();
    page.submit();
    await page.succeed(page.requests.at(-1), {});
    assert.ok(!page.$('#encryptionDialog').open);
    assert.ok(!page.$('#recoveryDialog').open);
    assert.strictEqual(page.requests.at(-1).name, 'getEncryption');
    assert.deepStrictEqual(page.toasts, []);
});

test('Escape forgets the password', async () => {
    const page = load();
    await page.answer({mailboxes: [mailbox()]});
    page.press('Turn on');
    page.$('#encryptionPassword').value = 'secret';
    page.$('#encryptionDialog').close();
    assert.strictEqual(page.$('#encryptionPassword').value, '');
});

test('a late answer leaves the next popup alone', async () => {
    for (const answer of [r => r.resolve({recoveryKey: 'ABCD'}), r => r.reject(failure('INTERNAL'))]) {
        const page = load();
        await page.answer({mailboxes: [mailbox({state: 'on'})]});
        page.press('Turn off');
        page.submit();
        const late = page.requests.at(-1);
        page.$('#encryptionCancel').handlers.click();
        page.$('#encryptionRecovery').handlers.click();
        page.$('#encryptionPassword').value = 'next';
        answer(late);
        await settle();
        assert.ok(page.$('#encryptionDialog').open);
        assert.strictEqual(page.$('#encryptionPassword').value, 'next');
        assert.strictEqual(page.$('#encryptionError').content, '');
    }
});
