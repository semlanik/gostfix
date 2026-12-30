// Tests of ../js/view.js with a small fake of jQuery: node --test view_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const evil = '<img src=x onerror=alert(1)>';

// load returns the functions of view.js. markup has every string that jQuery would
// read as HTML, calls has the calls of the other scripts.
function load(now) {
    const markup = [], calls = [];
    const add = (element, items, list = element.children) => {
        for (const item of items.flat()) {
            if (typeof item == 'string') {
                markup.push(item);
            } else if (item) {
                list.push(item);
            }
        }
        return element;
    };
    const create = html => {
        const attrs = new Map(), classes = new Set();
        const start = /^<([a-z0-9]+)([^>]*)>([^<]*)/.exec(html);
        const self = {
            tag: start ? start[1] : '', content: start ? start[3] : '', attrs: attrs, classes: classes, props: {}, handlers: {}, before: [], children: [],
            text: value => {
                if (value === undefined) return self.content;
                self.content = String(value);
                return self;
            },
            attr: (name, value) => {
                if (typeof name == 'object') {
                    Object.entries(name).forEach(([key, item]) => self.attr(key, item));
                    return self;
                }
                if (value === undefined) return attrs.get(name);
                if (name == 'class') {
                    self.addClass(value);
                }
                attrs.set(name, String(value));
                return self;
            },
            prop: (name, value) => { self.props[name] = value; return self; },
            addClass: names => { names.split(/\s+/).filter(Boolean).forEach(name => classes.add(name)); return self; },
            toggleClass: (name, on) => { if (on) classes.add(name); else classes.delete(name); return self; },
            append: (...items) => add(self, items),
            prepend: (...items) => { const first = []; add(self, items, first); self.before.unshift(...first); return self; },
            add: other => { self.children.push(other); return self; },
            html: value => { markup.push(value); return self; },
            on: (name, handler) => { self.handlers[name] = handler; return self; },
        };
        self[0] = self;
        if (start) {
            for (const [, name, value] of start[2].matchAll(/([a-z-]+)="([^"]*)"/g)) {
                self.attr(name, value);
            }
        }
        return self;
    };
    const $ = html => {
        if (typeof html != 'string') {
            return add(create(''), [html]);
        }
        markup.push(html);
        return create(html);
    };
    const context = {$: $, sendingButton: button => { button.sending = true; return button; }}; // of index.js
    for (const name of ['mailOpen', 'replyToMail', 'toggleMailSelection', 'toggleRead', 'restoreMail', 'markSpam', 'removeMail', 'downloadAttachment',
        'closeDetails', 'closeMail', 'openFolder', 'toggleDropDown', 'settings', 'logout']) {
        context[name] = (...values) => calls.push([name, ...values]);
    }
    if (now) {
        context.Date = class extends Date {
            constructor(...values) { super(...(values.length ? values : [now])); }
        };
    }
    vm.createContext(context);
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../js/view.js'), 'utf8'), context);
    // The document of an empty mail ends with an empty text.
    context.start = context.mailDocument({plainText: '', richText: '', locked: false}).split('<div')[0];
    return {view: context, markup: markup, calls: calls};
}

const all = element => [...element.before.flatMap(all), element, ...element.children.flatMap(all)];
const byTitle = (element, title) => all(element).find(item => item.attrs.get('title') == title);
const byID = (element, id) => all(element).find(item => item.attrs.get('id') == id);
const byClass = (element, name) => all(element).filter(item => item.classes.has(name));
const texts = element => all(element).map(item => item.content).filter(Boolean);
const click = element => {
    let stopped = false;
    element.handlers.click({stopPropagation: () => { stopped = true; }});
    return stopped;
};
const mail = fields => Object.assign({
    id: 'm1', folder: 'Inbox', from: 'Bob <bob@example.com>', sender: 'Bob', to: 'alice@example.com', cc: '', subject: 'Hello',
    date: 1700000000n, read: false, trash: false, spam: false, attachments: [],
}, fields);
const answer = fields => Object.assign({mail: mail(), plainText: 'text', richText: '', locked: false, replyTo: ['bob@example.com'], replyAllCc: []}, fields);

test('data is only text', () => {
    const {view, markup} = load();
    const bad = mail({id: evil, from: evil, sender: evil, to: evil, cc: evil, subject: evil, folder: evil, attachments: [{id: evil, fileName: evil, contentType: evil}]});
    const row = view.mailRow(bad), details = view.drawDetails(answer({mail: bad, plainText: evil}));
    const folders = view.drawFolders([{folder: evil, total: 1, unread: 1}]);
    const account = view.drawAccount({fullName: evil, mailboxes: [evil, evil + '2']}, 0);
    view.drawMailList([bad]);
    const found = view.drawMailList([bad], {text: evil, all: true}, true);
    assert.ok(markup.length > 10);
    assert.deepStrictEqual(markup.filter(html => html.includes('onerror') || html.includes('undefined')), []);
    assert.strictEqual(texts(row).filter(text => text == evil).length, 3); // sender, subject, file
    assert.strictEqual(texts(found).filter(text => text == evil).length, 4); // sender, folder, subject, file
    assert.strictEqual(texts(details).filter(text => text == evil).length, 3); // subject, from, file
    assert.ok(texts(details).includes('To: ' + evil));
    assert.ok(texts(details).includes('Cc: ' + evil));
    assert.ok(texts(folders).includes(evil));
    assert.strictEqual(texts(account).filter(text => text == evil).length, 2); // name, address
    assert.ok(texts(account).includes(evil + '2'));
});

test('the frame gets the mail last', () => {
    const {view} = load();
    const content = answer({richText: '<p>hi</p>'});
    const frame = all(view.drawDetails(content)).find(item => item.tag == 'iframe');
    assert.deepStrictEqual(Object.fromEntries(frame.attrs), {
        title: 'Mail',
        sandbox: 'allow-popups allow-popups-to-escape-sandbox',
        referrerpolicy: 'no-referrer',
        srcdoc: view.mailDocument(content),
    });
    assert.strictEqual([...frame.attrs.keys()].at(-1), 'srcdoc');
});

test('document of a mail', () => {
    const {view} = load();
    assert.ok(view.start.startsWith('<!DOCTYPE html>') && view.start.includes('<base target="_blank">'));
    const rich = '<b>bold</b><script>x</script>';
    assert.strictEqual(view.mailDocument(answer({richText: rich})), view.start + rich);
    assert.strictEqual(view.mailDocument(answer({plainText: '</div><script>alert("1")&\'\n'})),
        view.start + '<div style="white-space:pre-wrap">&lt;/div&gt;&lt;script&gt;alert(&quot;1&quot;)&amp;&#39;\n</div>');
    const locked = view.mailDocument(answer({plainText: 'plain', richText: '<p>rich</p>', locked: true}));
    assert.strictEqual(locked, view.start + '<div style="white-space:pre-wrap">' +
        'This mail is encrypted. Sign in again, or enter your recovery key in the settings under Security.</div>');
});

test('rows', () => {
    const {view} = load();
    const unread = view.mailRow(mail()), read = view.mailRow(mail({id: 'm2', read: true, subject: ''}));
    assert.strictEqual(unread.attrs.get('id'), 'mailm1');
    assert.ok(unread.classes.has('mail') && unread.classes.has('unread') && !unread.classes.has('read'));
    assert.ok(read.classes.has('read') && !read.classes.has('unread'));
    assert.ok(byID(unread, 'readListIconm1').classes.has('icon-unread'));
    assert.ok(byID(read, 'readListIconm2').classes.has('icon-read'));
    assert.strictEqual(byID(unread, 'mailCheckboxm1').attrs.get('type'), 'checkbox');
    assert.strictEqual(byID(unread, 'mailDatem1').content, view.dateText(1700000000n));
    assert.deepStrictEqual(texts(byTitle(unread, 'Bob <bob@example.com>')), ['Bob']);
    assert.ok(texts(read).includes('(no subject)'));
    // markSelection needs these.
    const marks = fields => ['sentMail', 'spamMail'].filter(name => view.mailRow(mail(fields)).classes.has(name));
    assert.deepStrictEqual([marks({}), marks({folder: 'Sent'}), marks({spam: true}), marks({folder: 'Sent', spam: true})],
        [[], ['sentMail'], ['spamMail'], ['sentMail', 'spamMail']]);
    assert.strictEqual(byClass(unread, 'files').length, 0);
    const files = view.mailRow(mail({attachments: [{id: 'a', fileName: 'a.txt'}, {id: 'b', fileName: 'b.txt'}]}));
    assert.strictEqual(byClass(files, 'files').length, 1);
    assert.deepStrictEqual(byClass(files, 'chip').map(chip => texts(chip).join()), ['a.txt', 'b.txt']);
    assert.deepStrictEqual(byClass(view.drawMailList([mail(), mail({id: 'm2'})]), 'mail').map(row => row.attrs.get('id')), ['mailm1', 'mailm2']);
});

test('empty folder', () => {
    const {view, markup} = load();
    const list = view.drawMailList([]);
    assert.ok(texts(list).includes('Folder is empty') || markup.some(html => html.includes('Folder is empty')));
    assert.strictEqual(byClass(list, 'empty').length, 1);
});

test('a search without results', () => {
    const {view} = load();
    const list = view.drawMailList([], {text: 'x', all: false}, false);
    assert.ok(texts(list).includes('No mails found'));
    assert.ok(!texts(list).includes('Folder is empty'));
    assert.strictEqual(byClass(list, 'empty').length, 1);
    assert.strictEqual(byClass(list, 'note').length, 0);
});

test('encrypted mails were searched', () => {
    const {view} = load();
    const note = 'Encrypted mails are only searched by sender, recipients and subject';
    for (const mails of [[], [mail()]]) {
        const list = view.drawMailList(mails, {text: 'x', all: false}, true);
        assert.strictEqual(byClass(list, 'note').length, 1);
        assert.ok(texts(byClass(list, 'note')[0]).includes(note));
        const elements = all(list);
        assert.ok(elements.indexOf(byClass(list, 'note')[0]) < elements.indexOf(elements.find(item => item.classes.has('empty') || item.classes.has('mail'))));
    }
    assert.strictEqual(byClass(view.drawMailList([mail()]), 'note').length, 0);
});

test('results of all mails show their folder', () => {
    const {view} = load();
    const list = view.drawMailList([mail({folder: 'Sent'})], {text: 'x', all: true}, false);
    assert.deepStrictEqual(byClass(list, 'mailFolder').map(item => item.content), ['Sent']);
    const folder = byClass(list, 'mailFolder')[0], sender = byTitle(list, 'Bob <bob@example.com>');
    assert.strictEqual(folder.tag, 'span');
    assert.ok(all(sender).includes(folder));
    assert.deepStrictEqual(texts(sender), ['Sent', 'Bob']);
    for (const search of [{text: 'x', all: false}, null]) {
        assert.strictEqual(byClass(view.drawMailList([mail({folder: 'Sent'})], search, false), 'mailFolder').length, 0);
    }
});

test('folders', () => {
    const {view, calls} = load();
    const folders = view.drawFolders([{folder: 'Inbox', total: 5, unread: 2}, {folder: 'Sent', total: 1, unread: 0}]);
    const inbox = byID(folders, 'folderInbox'), sent = byID(folders, 'folderSent');
    assert.ok(inbox.classes.has('folder') && inbox.classes.has('unread') && !sent.classes.has('unread'));
    assert.strictEqual(byID(folders, 'folderStatsInbox').content, '2');
    assert.strictEqual(byID(folders, 'folderStatsSent').content, '');
    click(sent);
    assert.deepStrictEqual(calls, [['openFolder', 'Sent']]);
});

test('account', () => {
    const {view, calls} = load();
    const two = view.drawAccount({fullName: 'ärger', mailboxes: ['a@example.com', 'b@example.com']}, '1');
    assert.strictEqual(byClass(two, 'avatar')[0].content, 'Ä');
    assert.ok(byID(two, 'emailSelector'));
    const links = all(two).filter(item => item.tag == 'a');
    assert.deepStrictEqual(links.map(link => [link.attrs.get('href'), link.content]), [['/m/0', 'a@example.com']]);
    assert.strictEqual(byClass(two, 'soft')[0].content, 'b@example.com');
    click(byTitle(two, 'Other mailboxes'));
    click(byTitle(two, 'Settings'));
    click(byTitle(two, 'Sign out'));
    assert.deepStrictEqual(calls, [['toggleDropDown', 'emailSelector'], ['settings'], ['logout']]);

    const one = view.drawAccount({fullName: '', mailboxes: ['zoe@example.com']}, 0);
    assert.strictEqual(byClass(one, 'avatar')[0].content, 'Z');
    assert.strictEqual(byID(one, 'emailSelector'), undefined);
    assert.strictEqual(byTitle(one, 'Other mailboxes'), undefined);
    const none = view.drawAccount({fullName: '', mailboxes: []}, 0);
    assert.strictEqual(byClass(none, 'avatar')[0].content, '');
    assert.strictEqual(byClass(none, 'soft')[0].content, '');
    assert.strictEqual(byClass(view.drawAccount({fullName: '😀x', mailboxes: ['a@example.com']}, 0), 'avatar')[0].content, '😀');
});

test('clicks in the list', () => {
    const {view, calls} = load();
    const row = view.mailRow(mail({attachments: [{id: 'a1', fileName: 'a.txt'}]}));
    click(row);
    click(byID(row, 'mailCheckboxm1'));
    click(byTitle(row, 'Mark as read or unread'));
    click(byTitle(row, 'Restore'));
    click(byTitle(row, 'Remove'));
    click(byClass(row, 'chip')[0]);
    assert.deepStrictEqual(calls.map(call => call.slice(0, 2)), [
        ['mailOpen', 'm1'], ['toggleMailSelection', 'm1'], ['toggleRead', 'm1'], ['restoreMail', 'm1'], ['removeMail', 'm1'], ['downloadAttachment', 'a1'],
    ]);
    assert.strictEqual(calls[3][2], view.closeMail);
    assert.notStrictEqual(calls[4][2], view.closeMail);
    assert.strictEqual(calls[5][2], 'a.txt');
    // They are in the row, a click on them would open the mail too.
    for (const name of ['check', 'actions', 'files']) {
        assert.ok(click(byClass(row, name)[0]), name);
    }
});

test('clicks in a mail', () => {
    const {view, calls} = load();
    const details = view.drawDetails(answer({mail: mail({trash: true, read: true, attachments: [{id: 'a1', fileName: 'a.txt'}]})}));
    assert.ok(byID(details, 'readIconm1').classes.has('icon-read'));
    for (const title of ['Mark as read or unread', 'Restore', 'Remove', 'Close']) {
        click(byTitle(details, title));
    }
    click(byClass(details, 'chip')[0]);
    assert.deepStrictEqual(calls, [
        ['toggleRead', 'm1'], ['restoreMail', 'm1', view.closeMail], ['removeMail', 'm1', view.closeMail], ['closeDetails'],
        ['downloadAttachment', 'a1', 'a.txt'],
    ]);
    assert.strictEqual(byTitle(view.drawDetails(answer()), 'Restore'), undefined);
});

test('the spam button', () => {
    const {view, calls} = load();
    click(byTitle(view.mailRow(mail()), 'Spam'));
    click(byTitle(view.mailRow(mail({spam: true})), 'Not spam'));
    click(byTitle(view.drawDetails(answer()), 'Spam'));
    click(byTitle(view.drawDetails(answer({mail: mail({spam: true})})), 'Not spam'));
    assert.deepStrictEqual(calls, [['markSpam', 'm1', true, undefined], ['markSpam', 'm1', false, undefined],
        ['markSpam', 'm1', true, view.closeMail], ['markSpam', 'm1', false, view.closeMail]]);
    for (const other of [mail({folder: 'Sent'}), mail({trash: true}), mail({trash: true, spam: true})]) {
        for (const element of [view.mailRow(other), view.drawDetails(answer({mail: other}))]) {
            assert.strictEqual(byTitle(element, 'Spam'), undefined);
            assert.strictEqual(byTitle(element, 'Not spam'), undefined);
        }
    }
    assert.ok(byTitle(view.mailRow(mail({folder: 'Sent', spam: true})), 'Not spam'), 'it can always go back');
});

test('the labels of a mail', () => {
    const {view} = load();
    const label = (fields, showFolder) => byClass(view.mailRow(mail(fields), showFolder), 'mailFolder').map(item => item.content);
    assert.deepStrictEqual(label({trash: true, spam: true}), ['Spam']);
    assert.deepStrictEqual(label({trash: true, folder: 'Sent'}), ['Sent']);
    assert.deepStrictEqual(label({trash: true, folder: 'Sent', spam: true}), ['Spam', 'Sent']);
    assert.deepStrictEqual(label({trash: true}), []);
    assert.deepStrictEqual(label({folder: 'Sent'}), [], 'the folder tells it');
    assert.deepStrictEqual(label({spam: true}), [], 'the folder tells it');
    assert.deepStrictEqual(label({spam: true}, true), ['Spam']);
    assert.deepStrictEqual(label({}, true), ['Inbox']);
    const row = view.mailRow(mail({trash: true, spam: true}));
    assert.ok(texts(row).indexOf('Spam') < texts(row).indexOf('Bob'), 'before the sender');
});

test('replying', () => {
    const {view, calls} = load();
    const content = answer({replyAllCc: ['carol@example.com']});
    const details = view.drawDetails(content);
    // Only these depend on whether the address can send.
    assert.deepStrictEqual(all(details).filter(item => item.sending).map(item => item.attrs.get('title')), ['Reply', 'Reply all']);
    click(byTitle(details, 'Reply'));
    click(byTitle(details, 'Reply all'));
    assert.deepStrictEqual(calls, [
        ['replyToMail', content, false], ['replyToMail', content, true],
    ]);
});

test('nobody else to reply to', () => {
    const {view} = load();
    const details = view.drawDetails(answer());
    assert.ok(byTitle(details, 'Reply'));
    assert.strictEqual(byTitle(details, 'Reply all'), undefined);
});

test('a locked mail has no reply', () => {
    const {view} = load();
    const details = view.drawDetails(answer({locked: true, replyAllCc: ['carol@example.com']}));
    assert.strictEqual(byTitle(details, 'Reply'), undefined);
    assert.strictEqual(byTitle(details, 'Reply all'), undefined);
});

test('copies', () => {
    const {view} = load();
    assert.ok(texts(view.drawDetails(answer({mail: mail({cc: 'carol@example.com'})})))
        .includes('Cc: carol@example.com'));
    assert.ok(!texts(view.drawDetails(answer())).some(text => text.startsWith('Cc:')));
});

test('dates', () => {
    const now = Date.UTC(2026, 5, 16, 12), day = 86400;
    const {view} = load(now);
    const seconds = now / 1000;
    assert.match(view.dateText(BigInt(seconds)), /^\d\d:\d\d$/);
    assert.strictEqual(view.dateText(seconds), view.dateText(BigInt(seconds)));
    for (const days of [7, 14]) { // the same day of the week
        assert.match(view.dateText(BigInt(seconds - days * day)), /^Jun \d+$/);
    }
    assert.match(view.dateText(BigInt(seconds - 400 * day)), /2025$/);
});
