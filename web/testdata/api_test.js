// Tests of ../js/api.js with a fake fetch: node --test api_test.js
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');

const source = fs.readFileSync(path.join(__dirname, '../js/api.js'), 'utf8');

// field is a protobuf field with bytes, all messages here are short.
const field = (number, bytes) => [number << 3 | 2, bytes.length, ...bytes];
const text = value => [...Buffer.from(value)];
const frame = (flag, bytes) => [flag, 0, 0, 0, bytes.length, ...bytes];
const trailer = lines => frame(0x80, text(lines));

const keepAlive = frame(0, field(1, []));
const newMail = id => frame(0, field(2, field(1, text(id))));
const stats = folder => frame(0, field(3, field(1, field(1, text(folder)))));

const answer = (...frames) => new Response(new Uint8Array(frames.flat()), {headers: {'content-type': 'application/grpc-web+proto'}});
const refusal = code => new Response(null, {headers: {'content-type': 'application/grpc-web+proto', 'grpc-status': code, 'grpc-message': 'no'}});

// settle waits until all promises have run.
const settle = async () => {
    for (let i = 0; i < 5; i++) {
        await new Promise(resolve => setImmediate(resolve));
    }
};

// load runs the script like a page. fetch is called for each request.
function load(fetch, pathname = '/m/0') {
    const page = {requests: [], timers: new Map(), visits: [], errors: [], listeners: new Set()};
    page.window = {location: {origin: 'https://mail.example.com', pathname, set href(url) { page.visits.push(url); }}};
    page.document = {
        visibilityState: 'visible',
        addEventListener: (name, listener) => page.listeners.add(listener),
        removeEventListener: (name, listener) => page.listeners.delete(listener),
    };
    page.show = state => {
        page.document.visibilityState = state;
        [...page.listeners].forEach(listener => listener());
    };
    let last = 0;
    const setTimer = (callback, delay) => {
        page.timers.set(++last, {callback, delay});
        return last;
    };
    // The delays of all timers, and run for the one with this delay.
    page.delays = () => [...page.timers.values()].map(timer => timer.delay);
    page.run = async delay => {
        const [id, timer] = [...page.timers].find(entry => entry[1].delay === delay);
        page.timers.delete(id);
        timer.callback();
        await settle();
    };
    // Not in a context of vm: it would have other classes for bytes than Response.
    globalThis.fetch = (url, options) => {
        page.requests.push({url, options});
        return fetch(url, options, page.requests.length);
    };
    page.api = new Function('window', 'document', 'setTimeout', 'clearTimeout', 'console', source + ';return api;')(
        page.window, page.document, setTimer, id => page.timers.delete(id), {error: error => page.errors.push(error)});
    return page;
}

async function failureOf(page) {
    try {
        await page.api.mail.getAccount({});
    } catch (error) {
        return page.api.failure(error);
    }
    assert.fail('no error');
}

// live is an answer that stays open. send adds a message, end ends it.
function live(options) {
    const connection = {};
    const body = new ReadableStream({start(controller) {
        connection.send = bytes => controller.enqueue(new Uint8Array(bytes));
        connection.end = () => controller.close();
        options.signal.addEventListener('abort', () => {
            connection.aborted = true;
            try { controller.error(options.signal.reason); } catch { /* it has ended */ }
        });
    }});
    connection.response = new Response(body, {headers: {'content-type': 'application/grpc-web+proto'}});
    return connection;
}

function subscribe(page) {
    const events = [];
    const end = page.api.subscribe('alice@example.com', {
        connected: missed => events.push(missed ? 'connected late' : 'connected'),
        mail: mail => events.push('mail ' + mail.id),
        stats: folders => events.push('stats ' + folders.map(folder => folder.folder)),
    });
    return {events, end};
}

test('a call', async () => {
    const page = load(async () => answer(frame(0, [...field(1, text('Alice Smith')), ...field(2, text('alice@example.com'))]), trailer('grpc-status: 0\r\n')));
    const account = await page.api.mail.getAccount({}, page.api.background);
    assert.strictEqual(account.fullName, 'Alice Smith');
    assert.deepStrictEqual(account.mailboxes, ['alice@example.com']);
    const {url, options} = page.requests[0];
    assert.strictEqual(url, 'https://mail.example.com/gostfix.v1.MailService/GetAccount');
    assert.strictEqual(options.method, 'POST');
    assert.strictEqual(options.headers.get('content-type'), 'application/grpc-web+proto');
    assert.strictEqual(options.headers.get('gostfix-background'), '1');
    assert.notStrictEqual(options.credentials, 'omit');
    await page.api.mail.getAccount({});
    assert.strictEqual(page.requests[1].options.headers.get('gostfix-background'), null);
});

test('no server', async () => {
    assert.strictEqual((await failureOf(load(async () => { throw new TypeError('Failed to fetch'); }))).code, 'UNAVAILABLE');
    for (const status of [502, 503, 504]) {
        const page = load(async () => new Response('<html>', {status, headers: {'content-type': 'text/html'}}));
        assert.strictEqual((await failureOf(page)).code, 'UNAVAILABLE', status);
        assert.deepStrictEqual(page.visits, []);
    }
});

test('error with a reason', async () => {
    // google.rpc.Status with an ErrorDetail: REASON_MAIL_LOCKED is 6.
    const detail = [...field(1, text('type.googleapis.com/gostfix.v1.ErrorDetail')), ...field(2, [8, 6])];
    const status = Buffer.from([8, 9, ...field(2, text('locked')), ...field(3, detail)]).toString('base64').replace(/=+$/, '');
    const page = load(async () => answer(trailer('grpc-status: 9\r\ngrpc-message: locked\r\ngrpc-status-details-bin: ' + status + '\r\n')));
    assert.deepStrictEqual(await failureOf(page), {code: 'FAILED_PRECONDITION', reason: 'MAIL_LOCKED', text: 'locked'});
});

test('error without a reason', async () => {
    const page = load(async () => answer(trailer('grpc-status: 5\r\ngrpc-message: %C3%A4\r\n')));
    assert.deepStrictEqual(await failureOf(page), {code: 'NOT_FOUND', reason: '', text: 'ä'});
    assert.deepStrictEqual(page.visits, []);
});

test('the login page opens once', async () => {
    const page = load(async () => refusal('16'));
    const codes = await Promise.all([failureOf(page), failureOf(page)]);
    assert.deepStrictEqual(codes.map(failure => failure.code), ['UNAUTHENTICATED', 'UNAUTHENTICATED']);
    assert.deepStrictEqual(page.visits, ['/login']);

    const register = load(async () => refusal('16'), '/register');
    await failureOf(register);
    assert.deepStrictEqual(register.visits, []);
});

test('events', async () => {
    let connection;
    const page = load(async (url, options) => (connection = live(options)).response);
    const {events, end} = subscribe(page);
    await settle();
    connection.send(keepAlive);
    connection.send(newMail('n1'));
    connection.send(keepAlive);
    connection.send(stats('Inbox'));
    await settle();
    assert.deepStrictEqual(events, ['connected', 'mail n1', 'stats Inbox']);
    end();
    await settle();
    assert.ok(connection.aborted);
    assert.deepStrictEqual(page.delays(), []);
    assert.strictEqual(page.requests.length, 1);
    page.show('visible');
    await settle();
    assert.strictEqual(page.requests.length, 1);
});

test('subscribe waits longer after each error', async () => {
    let connection = null;
    const page = load(async (url, options, count) => {
        if (count < 9) {
            throw new TypeError('Failed to fetch');
        }
        return (connection = live(options)).response;
    });
    const {events} = subscribe(page);
    await settle();
    for (const seconds of [1, 2, 4, 8, 16, 32, 60, 60]) {
        assert.deepStrictEqual(page.delays(), [seconds * 1000]);
        await page.run(seconds * 1000);
    }
    connection.send(keepAlive);
    await settle();
    connection.end();
    await settle();
    assert.deepStrictEqual(page.delays(), [1000]); // a message starts it again
    await page.run(1000);
    connection.send(keepAlive);
    await settle();
    assert.deepStrictEqual(events, ['connected late', 'connected late']);
});

test('subscribe ends with the session', async () => {
    for (const refuse of [() => refusal('16'), () => answer(keepAlive, trailer('grpc-status: 16\r\n'))]) {
        const page = load(async () => refuse());
        subscribe(page);
        await settle();
        assert.deepStrictEqual(page.visits, ['/login']);
        assert.deepStrictEqual(page.delays(), []);
        page.show('hidden');
        page.show('visible');
        await settle();
        assert.strictEqual(page.requests.length, 1);
    }
});

test('silence is an error', async () => {
    let connection;
    const page = load(async (url, options) => (connection = live(options)).response);
    subscribe(page);
    await settle();
    connection.send(keepAlive);
    await settle();
    assert.deepStrictEqual(page.delays(), [75000]);
    await page.run(75000);
    assert.ok(connection.aborted);
    assert.deepStrictEqual(page.delays(), [1000]);
});

test('a hidden page has no connection', async () => {
    const connections = [];
    const page = load(async (url, options) => {
        connections.push(live(options));
        return connections.at(-1).response;
    });
    const {events} = subscribe(page);
    await settle();
    page.show('hidden');
    await settle();
    assert.ok(connections[0].aborted);
    assert.deepStrictEqual(page.delays(), []);
    page.show('visible');
    await settle();
    connections[1].send(keepAlive);
    await settle();
    assert.deepStrictEqual(events, ['connected late'], 'it was hidden before it was connected');
    assert.strictEqual(connections.length, 2);
});

test('a page that starts hidden', async () => {
    let connection;
    const page = load(async (url, options) => (connection = live(options)).response);
    page.document.visibilityState = 'hidden';
    const {events} = subscribe(page);
    await settle();
    assert.strictEqual(page.requests.length, 0);
    page.show('visible');
    await settle();
    assert.strictEqual(page.requests.length, 1);
    connection.send(keepAlive);
    await settle();
    assert.deepStrictEqual(events, ['connected late']);
});

test('a mistake in a handler', async () => {
    let connection;
    const page = load(async (url, options) => (connection = live(options)).response);
    page.api.subscribe('alice@example.com', {mail: () => { throw new Error('mistake'); }});
    await settle();
    connection.send(newMail('n1'));
    await settle();
    assert.strictEqual(page.errors.length, 1);
    assert.deepStrictEqual(page.delays(), [75000]);
});
