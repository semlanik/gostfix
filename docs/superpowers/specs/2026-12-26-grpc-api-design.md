# gRPC API for the web interface

Status: `grpc-go` and `connect-es` chosen on 2026-12-26, the plan follows. "My call" marks decisions that nobody asked for explicitly.

## Intent

The browser uses a gRPC API instead of plain REST. The API has to be secure, has to go through an nginx proxy, and a separate
Android app will use it directly in the future.

Today the scripts send jQuery requests to about 15 addresses and open a WebSocket for live updates. Most answers are HTML made by Go
templates, so nothing but the page could use them.

## Goals

- All calls of the page's scripts are gRPC, also attachments and live updates. The old addresses and the WebSocket are removed.
- One API definition for the browser and other programs. It returns data, not HTML.
- An unmodified gRPC client (C++, Android) can talk to it. Nothing of the library of the server is visible to it.
- It works with and without nginx, and the browser part also with the nginx configurations that exist today.

## Not part of this

- The Android app, and signing in with a token. Until the app exists that would be an unused public entrance (my call).
- The administrator console. `/admin` stays a stub, the unused call of `admin.js` to `/s` goes away.
- New features of the web interface, and changes of the stored data.

It has failed if a method can be called without a session by mistake, a mail can run a script in the page, or an existing
installation loses its web interface with the update.

## Approaches

- **Chosen: `grpc-go` behind the web server of Go, with a small translation of our own for the browser.** The services implement the
  standard generated interface, without a layer in between. Same port, certificate, cookie and limits as today. Browsers can't read the
  trailers with the result of a gRPC call, so gRPC-Web sends them in the body: that is what the translation does. It knows no methods
  and doesn't grow with the API. The throwaway version has 59 lines. `ServeHTTP` of `grpc-go` is marked as experimental, but passed all
  tests. If it is ever removed, `grpc-go` runs with its own server on an internal port.
- **`connect-go`.** Has the translation built in and is made for `net/http`, but it is a smaller project with its own server code, and
  replacing it later would mean changes in all services. Not worth it for a translation this small.
- **`grpc-go` and Envoy.** One more service to install, update and secure in a one-container mail server.
- **`grpc-go` with the wrapper `improbable-eng/grpc-web`.** Its maintenance couldn't be confirmed.

The `.proto` files don't depend on this choice.

## API

`api/gostfix/v1/api.proto`, package `gostfix.v1`. Messages of its own, not those of `common/gostfix.proto`: these are also the format of
the database (my call).

| Service | Methods |
| --- | --- |
| `MailService` | `GetAccount` (name, addresses), `ListFolders` (with counters), `GetFolderStat`, `ListMails`, `GetMail`, `UpdateMail` (read, trash), `DeleteMail`, `SendMail`, `DownloadAttachment` (stream), `Subscribe` (stream) |
| `SettingsService` | `UpdateAccount`, `GetEncryption`, `SetEncryption`, `CreateRecoveryKey`, `UnlockKeys` |
| `RegistrationService` | `CheckName` |

- A mailbox is named by its address, not by its position as today, because positions change. The page address `/m/0` stays.
- `GetMail` returns the texts, `locked` instead of the header `X-Mail-Locked`, and marks the mail as read like today. The texts of sent mails
  are stored escaped, the server undoes that.
- `Subscribe` sends new mails, counters, and a `KeepAlive` message every 30 seconds. Its first message says that it is connected.
- `DownloadAttachment` sends parts of 64 KiB.
- `ListMails` has pages of 50 and no limit that a client can choose. `Subscribe` sends the data of the list, never the texts of a mail.
- `trash` is also true for mails in the folder `Trash` of old databases, as today.
- `GetAccount` also tells the size of the largest mail. It comes from `message_size_limit` in `main.cf`, and is
  32 MiB if that is larger or 0, which means no limit.
- Later versions only add fields and methods. Numbers are never used again.

Pages, static files and the forms for login, logout and registration stay plain HTTP. They are pages, not calls of a script.

## Security

- **Signed in by default.** One check in front of all methods, before the body is read. Only a list of public methods is excepted, and
  it contains just `CheckName`. A test goes through all registered methods and fails if another one works without a session.
- The check reads the cookie and passes on the user and the session token, which the keyring, the notifier, a new password and sending
  need. It is the only place that knows how somebody signed in, so that tokens of an app can be added there. These should be separate
  for each device, revocable, and not usable for SMTP. `SendMail` signs in at postfix with the session token today, so it will need
  another way for them.
- **Only the user extends a session.** `Subscribe`, and calls that the page makes on its own after it connected again (header
  `gostfix-background: 1`), check the session without extending it or the life of the keys. Otherwise a page that nobody looks at would stay
  signed in forever. The header can only shorten a session, so it needs no protection.
- If the database can't be asked, the answer is `UNAVAILABLE` and the session stays.
- **The cookie stays as it is:** encrypted, `HttpOnly`, `SameSite=Lax`. JavaScript never gets a token.
- **Own data only:** every method checks that the mailbox, mail or attachment belongs to the user, with tests for a foreign one. The storage
  doesn't check mailboxes, so all methods with one use the same check against the addresses of the user. It also reports success for
  changes of a mail that doesn't exist: it gets the error `common.ErrMailNotFound`, also for malformed ids.
- **Other websites are refused** by the `CrossOriginProtection` that exists.
- **Only gRPC and gRPC-Web.** The types are `application/grpc` and `application/grpc-web`, each also with `+proto`.
  Everything else is refused with 415, also `application/grpc-web-text`. No server reflection.
- Refusals before `grpc-go` are answers without a body and with the status in the headers, which both formats know.
- **Limits:** 32 MiB for `SendMail`, 1 MiB for all others, set by address before `grpc-go` reads the body. Its own limit of 4 MiB is
  raised to 32 MiB. A finished message that is larger than `message_size_limit` is refused before postfix sees it. Compressed requests aren't
  supported, so a small one can't become large. The limits for parallel downloads and slow readers stay.
- The translation has its own tests with broken and unexpected input, because everybody can reach it.
- **Time limits** of the connection are set through `http.ResponseController`, which the entrance puts into the context. An attachment has
  5 minutes. Each message of `Subscribe` moves the limit for writing to 40 seconds later, so a page that vanished or doesn't read is
  dropped. `Subscribe` removes the read limit only after its request was read completely.
- `Subscribe` ends with the session: at logout, a new password in another session, or expiry, as today. It doesn't extend the session.
- **The page inserts data only as text.** Mails stay in the sandboxed frame. `sandbox` and `referrerpolicy` are set before the document, and
  plain text is escaped in it.
- `ws:` and `wss:` are removed from the content policy. All other headers stay.
- Errors have a code and a short text. Details are only logged, and never passwords, recovery keys or texts of mails.

| Case | Code |
| --- | --- |
| No session. Only this one leads to the login page | `UNAUTHENTICATED` |
| Wrong password, encryption or registration forbidden | `PERMISSION_DENIED` |
| Not there, or of somebody else | `NOT_FOUND` |
| Invalid values, wrong recovery key | `INVALID_ARGUMENT` |
| Mail or keys are locked, account changed meanwhile | `FAILED_PRECONDITION` |
| Too many downloads, request or mail too large | `RESOURCE_EXHAUSTED` |
| Server is stopping or the database doesn't answer | `UNAVAILABLE` |
| Everything else | `INTERNAL` |

A detail with a reason tells cases with the same code apart: the message `ErrorDetail` with an enum, both in `api.proto`, sent like all details in
`grpc-status-details-bin`. Not `google.rpc.ErrorInfo`, whose reasons are strings that no generated code knows (my call).
`Subscribe` ends with `UNAUTHENTICATED` when the session ended, and with `UNAVAILABLE` when the server stops.
The page connects again with growing pauses after every error except `UNAUTHENTICATED`, also after a lost connection.

## nginx

Tested on 2026-12-26 with a throwaway `grpc-go` server and nginx 1.18.0 and 1.30.9: single calls, errors, 30 MiB, live updates, and a
client that leaves.

| nginx passes on with | gRPC-Web (browser) | gRPC (app) |
| --- | --- | --- |
| `grpc_pass`, unencrypted or TLS to gostfix | works | works |
| `proxy_pass` | works | fails |

The browser was Firefox 162 with `connect-es`, over HTTP/2 and HTTP/1.1, directly and through both versions. `grpcio` 1.86.1, which has
the same core as the C++ library, works directly and through `grpc_pass` of 1.30.9 without changes.

- One block serves both, in the README and in the example of the wizard:

  ```
  location /gostfix.v1. {
      grpc_pass grpc://localhost:65200;   # grpcs:// if gostfix has tls_cert
      grpc_set_header Host $host;
      grpc_set_header X-Forwarded-Proto $scheme;
      grpc_read_timeout 5m;
  }
  ```

  `client_max_body_size` is 40m in both examples, and `listen 443 ssl http2` turns HTTP/2 on, which nginx 1.18 knows too. The WebSocket
  block and the headers for it go away. The example of the wizard uses `grpcs://`, because the wizard always sets a certificate.
- Without `tls_cert` gostfix also accepts unencrypted HTTP/2, which `grpc_pass` needs.
- **Existing configurations keep working for the browser.** nginx may hold live updates back until the stream ends (seen with both
  versions). The translation sends `X-Accel-Buffering: no` with all answers, which fixed it in all tested cases.
- nginx cuts silent streams, by default after 60 seconds. That is why there is a message every 30 seconds.

## Browser

- `connect-es` 2 with its gRPC-Web transport, about 36 KB compressed in the test. Its sources are in `web/api/` with a lock file, the result is committed as `web/js/api.js`,
  like jQuery. Building gostfix needs no Node, only changing the API does (my call). The bundle contains the checksum of the `.proto` file,
  and a Go test fails if it is outdated. Licences of the libraries stay in it.
- Folders, mail list, details and status line are drawn by JavaScript. Their Go templates go away, the look stays the same. jQuery stays.
- The page compares the text with the largest size from `GetAccount` before it is sent: behind nginx a refused large request often arrives only as a lost connection.
- `Subscribe` runs only while the page is visible, and connects again with growing pauses. The page then loads counters and list
  again, so nothing is missed (my call). Reason: with HTTP/1.1 browsers allow only about 6 connections per server, and streams of hidden
  tabs would block the others. It also fixes that live updates never come back today.
- A tab that was open during the update has to be loaded again.

## Server

- The API is a part of `web/` and uses the storage, keyring and notifier that exist. The notifier gets streams instead of WebSockets,
  `gorilla/websocket` goes away.
- `ReadTimeout` is 5 minutes. A stream has to live longer, also with HTTP/1.1: `net/http` of Go 1.26 and later takes the limit back
  itself once the request was read.
- `grpc-go` runs methods in goroutines of their own, where a panic would end the whole program, with the delivery of mails. Interceptors
  turn it into `INTERNAL`.
- The Go code is generated in the Dockerfile like that of the other `.proto` files, with versions from `go.mod`. The README doesn't say how to
  do it by hand yet, that is added for all three files.

## Tests

- Each method: the good case, no session, foreign data, limits. Both protocols, over HTTP/1.1, HTTP/2 and unencrypted HTTP/2.
- Streams: end of the session, client leaves, stop of the server, longer than `ReadTimeout`.
- Scripts with the Node tests that exist, with HTML in subject, sender, folder and file names.
- nginx in Docker with the example of the wizard and the old configuration of the README, skipped without Docker.
- An unmodified `grpcio` client, by hand before the release.

## Left to the builder

Names of messages and fields, the split into files, and the order of the work. The old addresses are removed last, so that the web
interface works after each step.
