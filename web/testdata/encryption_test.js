// Tests of ../js/encryption.js with a small fake of jQuery: node --test encryption_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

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
    const elements = {}, requests = [], timers = [];
    const $ = selector => selector.startsWith('#') ? elements[selector] = elements[selector] || element() : element();
    $.ajax = request => { requests.push(request); };
    const context = vm.createContext({$: $, setTimeout: callback => timers.push(callback), clearTimeout: () => {}});
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/encryption.js'), 'utf8'), context);
    context.initEncryption();
    const page = {
        $: $, requests: requests, timers: timers,
        answer: state => requests.at(-1).success(Object.assign({allowed: true, locked: false}, state)),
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

const mailbox = fields => Object.assign({email: 'a@example.com', state: 'off', total: 340, remaining: 0, failed: 0, waiting: false}, fields);

test('states and buttons', () => {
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
        page.answer(Object.assign({mailboxes: [mailbox(fields)]}, state));
        assert.deepStrictEqual(page.rows(), [['a@example.com', ...want]]);
        const running = /^(En|De)crypting/.test(want[0]);
        assert.strictEqual(page.timers.length, running ? 1 : 0, want[0]);
        const note = state.locked ? /Enter your recovery key/ : state.allowed === false ? /administrator/ : /^$/;
        assert.match(page.$('#encryptionNote').content, note);
        assert.strictEqual(page.$('#encryptionUnlock').shown, !!state.locked);
        assert.strictEqual(page.$('#encryptionRecovery').shown, (fields.state || 'off') != 'off' && !state.locked);
    }
});

test('it asks again while something is converted', () => {
    const page = load();
    page.answer({mailboxes: [mailbox({state: 'sealing', remaining: 1})]});
    page.timers[0]();
    assert.strictEqual(page.requests.length, 2);
    page.answer({mailboxes: [mailbox({state: 'on'})]});
    assert.strictEqual(page.timers.length, 1);
    assert.strictEqual(page.rows()[0][1], 'On');
});

test('turning on explains, asks and shows the recovery key once', () => {
    const page = load();
    page.answer({mailboxes: [mailbox()]});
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
    assert.strictEqual(request.type, 'POST');
    assert.deepStrictEqual(Object.assign({}, request.data), {action: 'on', mailbox: 'a@example.com', password: 'secret', recoveryKey: ''});
    request.success({recoveryKey: 'ABCD-EFGH'});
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
    page.$('#recoveryStored').handlers.click();
    assert.ok(!page.$('#recoveryDialog').open);
    assert.strictEqual(page.$('#recoveryKey').content, '');
    assert.strictEqual(page.requests.length, 3, 'the state is loaded again');
});

test('cancel changes nothing', () => {
    const page = load();
    page.answer({mailboxes: [mailbox({state: 'on'})]});
    page.press('Turn off');
    assert.match(page.popup(), /readable for everybody who gets the database/);
    assert.doesNotMatch(page.popup(), /locked/);
    page.$('#encryptionCancel').handlers.click();
    assert.ok(!page.$('#encryptionDialog').open);
    assert.strictEqual(page.requests.length, 1);
});

test('turning off with locked keys warns', () => {
    const page = load();
    page.answer({locked: true, mailboxes: [mailbox({state: 'on'})]});
    page.press('Turn off');
    assert.match(page.popup(), /stay unreadable until you enter your recovery key/);
});

test('errors stay in the popup', () => {
    const page = load();
    page.answer({locked: true, mailboxes: [mailbox({state: 'on'})]});
    page.$('#encryptionUnlock').handlers.click();
    assert.ok(page.$('#encryptionRecoveryKeyField').shown);
    page.$('#encryptionRecoveryKey').value = 'x';
    for (const [status, message] of [[400, /recovery key is wrong/], [401, /password is wrong/], [403, /administrator/], [409, /Reload/], [500, /try again/], [0, /doesn't answer/]]) {
        page.submit();
        assert.strictEqual(page.requests.at(-1).data.action, 'unlock');
        page.requests.at(-1).error({status: status});
        assert.ok(page.$('#encryptionDialog').open);
        assert.match(page.$('#encryptionError').content, message);
    }
});

test('trying again keeps the direction', () => {
    for (const [state, action] of [['sealing', 'on'], ['opening', 'off']]) {
        const page = load();
        page.answer({mailboxes: [mailbox({state: state, remaining: 1, failed: 1})]});
        page.press('Try again');
        page.submit();
        assert.strictEqual(page.requests.at(-1).data.action, action);
        assert.ok(!page.$('#encryptionRecoveryKeyField').shown);
    }
});

test('a new recovery key', () => {
    const page = load();
    page.answer({mailboxes: [mailbox({state: 'on'})]});
    page.$('#encryptionRecovery').handlers.click();
    assert.match(page.popup(), /old recovery key/);
    page.submit();
    assert.strictEqual(page.requests.at(-1).data.action, 'recovery');
});

test('the state can not be read', () => {
    const page = load();
    page.requests[0].error({status: 500});
    assert.match(page.$('#encryptionNote').content, /Reload the page/);
    assert.strictEqual(page.timers.length, 0);
});

test('a second mailbox has no recovery key of its own', () => {
    const page = load();
    page.answer({mailboxes: [mailbox()]});
    page.press('Turn on');
    page.submit();
    page.requests.at(-1).error({status: 400});
    assert.match(page.$('#encryptionError').content, /can't be changed/);
    page.submit();
    page.requests.at(-1).success({recoveryKey: ''});
    assert.ok(!page.$('#recoveryDialog').open);
    assert.ok(!page.$('#encryptionDialog').open);
});

test('Escape forgets the password', () => {
    const page = load();
    page.answer({mailboxes: [mailbox()]});
    page.press('Turn on');
    page.$('#encryptionPassword').value = 'secret';
    page.$('#encryptionDialog').close();
    assert.strictEqual(page.$('#encryptionPassword').value, '');
});

test('a late answer leaves the next popup alone', () => {
    for (const answer of [r => r.success({recoveryKey: 'ABCD'}), r => r.error({status: 500})]) {
        const page = load();
        page.answer({mailboxes: [mailbox({state: 'on'})]});
        page.press('Turn off');
        page.submit();
        const late = page.requests.at(-1);
        page.$('#encryptionCancel').handlers.click();
        page.$('#encryptionRecovery').handlers.click();
        page.$('#encryptionPassword').value = 'next';
        answer(late);
        assert.ok(page.$('#encryptionDialog').open);
        assert.strictEqual(page.$('#encryptionPassword').value, 'next');
        assert.strictEqual(page.$('#encryptionError').content, '');
    }
});
