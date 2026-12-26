// The gRPC API for the scripts of the pages, as the global "api". See build.sh.
import { Code, ConnectError, createClient } from '@connectrpc/connect';
import { createGrpcWebTransport } from '@connectrpc/connect-web';
import {
    ErrorDetailSchema, MailService, Reason, RegistrationService, SettingsService,
} from './gen/gostfix/v1/api_pb.js';

const maxSilence = 75000; // the server sends something every 30 seconds
const maxWait = 60000;

let leaving = false;

// signedOut opens the login page, once: many calls may fail together.
function signedOut(error) {
    if (ConnectError.from(error).code === Code.Unauthenticated && !leaving && window.location.pathname !== '/register') {
        leaving = true;
        window.location.href = '/login';
    }
}

async function* watched(messages) {
    try {
        yield* messages;
    } catch (error) {
        signedOut(error);
        throw error;
    }
}

const session = next => async request => {
    try {
        const answer = await next(request);
        return answer.stream ? { ...answer, message: watched(answer.message) } : answer;
    } catch (error) {
        signedOut(error);
        throw error;
    }
};

const transport = createGrpcWebTransport({ baseUrl: window.location.origin, interceptors: [session] });

export const mail = createClient(MailService, transport);
export const settings = createClient(SettingsService, transport);
export const registration = createClient(RegistrationService, transport);

// background is for calls that nobody asked for, they don't extend the session.
export const background = { headers: { 'gostfix-background': '1' } };

// failure describes an error with the names of api.proto.
export function failure(problem) {
    const error = ConnectError.from(problem);
    let code = error.code;
    if (error.cause && error.cause.name === 'TypeError') {
        code = Code.Unavailable; // fetch found no server, or lost it
    }
    const reason = error.findDetails(ErrorDetailSchema).map(detail => detail.reason).find(value => value);
    return {
        code: Code[code].replace(/(?!^)[A-Z]/g, letter => '_' + letter).toUpperCase(),
        reason: Reason[reason] || '',
        text: error.rawMessage,
    };
}

// subscribe calls the handlers connected(missed), mail(summary) and stats(folders) as long
// as the page is visible: HTTP/1.1 has only a few connections for all tabs. It
// connects again after errors, but not after the end of the session. missed tells that
// something may have happened between the call and the connection. The result ends it.
export function subscribe(mailbox, handlers) {
    let current = null; // the running attempt
    let timer = 0;
    let wait = 1000;
    let ended = false;
    let missed = document.visibilityState !== 'visible';

    function call(name, value) {
        try {
            if (handlers[name]) {
                handlers[name](value);
            }
        } catch (error) {
            console.error(error); // a mistake in a page is no reason to connect again
        }
    }

    async function listen() {
        const attempt = new AbortController();
        current = attempt;
        let silence = 0;
        const alive = () => {
            clearTimeout(silence);
            silence = setTimeout(() => attempt.abort(), maxSilence);
        };
        let first = true;
        const late = missed;
        missed = true; // for all attempts but the first
        alive();
        try {
            for await (const { event } of mail.subscribe({ mailbox }, { signal: attempt.signal })) {
                if (current !== attempt) {
                    return;
                }
                alive();
                wait = 1000;
                if (event.case === 'keepAlive' && first) {
                    first = false;
                    call('connected', late);
                } else if (event.case === 'newMail') {
                    call('mail', event.value);
                } else if (event.case === 'stats') {
                    call('stats', event.value.folders);
                }
            }
        } catch (error) {
            if (ConnectError.from(error).code === Code.Unauthenticated) {
                end();
            }
        } finally {
            clearTimeout(silence);
        }
        if (current === attempt) {
            current = null;
            timer = setTimeout(listen, wait);
            wait = Math.min(2 * wait, maxWait);
        }
    }

    function stop() {
        clearTimeout(timer);
        const attempt = current;
        current = null;
        if (attempt) {
            attempt.abort();
        }
    }

    function visibility() {
        stop();
        if (!ended && document.visibilityState === 'visible') {
            wait = 1000;
            listen();
        }
    }

    function end() {
        ended = true;
        document.removeEventListener('visibilitychange', visibility);
        stop();
    }

    document.addEventListener('visibilitychange', visibility);
    visibility();
    return end;
}
