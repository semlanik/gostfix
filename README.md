# gostfix

gostfix is simple go-based mail-manager for postfix with web interface

Supported features:

- ~Web admin interface~
- Web mail interface
- ~gRPC admin interface~
- ~POP3 inteface~
- ~IMAP interface~
- SASL authentication

# Prerequesties

gostfix only works on Linux-like operating systems

- go 1.26 or higher
- mongo 4.4 or higher
- protobuf 3.6.1 or higher
- nginx 1.18.0 or higher with HTTP/2 and gRPC, if you use it

# Generated code

The Go code of the `.proto` files isn't in git. The Docker image generates it on its own, for work on the source run this once, and again after
changes. It needs `protoc`, the plugins have the versions from `go.mod`:

```
export GOBIN=$PWD/bin PATH=$PWD/bin:$PATH
go install tool
protoc --go_out=. -Icommon common/gostfix.proto
protoc --go_out=. -Iservice service/service.proto
protoc --go_out=. --go_opt=module=gostfix --go-grpc_out=. --go-grpc_opt=module=gostfix -Iapi api/gostfix/v1/api.proto
```

# Installation and setup

`gostfixwizard` sets up gostfix and postfix in one Docker container and keeps all data in a directory of your choice.
It needs Docker with Compose v2 and Go 1.26 or higher. Start it in the source directory:

```
go run ./gostfixwizard
```

It asks for

- the data directory: mail, database, certificates, postfix queue and configuration are stored there
- the mail domain and the host name of the server
- MongoDB: a separate container or the address of an existing server
- mailboxes: one per account or many per account
- the way of new mail from postfix to gostfix, see [Delivery](#delivery)
- the default user
- how users reach the web interface: directly, or through a web server of this machine, see below
- the address for the mail ports, and whether mail programs can send through port 587
- the certificate: Let's Encrypt, your own files or self-signed

Empty passwords are generated.

## Certificates

The containers only use copies in `certs/` of the data directory. With Let's Encrypt the certbot of this machine requests and renews
the certificate, so it has to be installed, for example with `apt install certbot`, and the wizard has to run as root. The other
kinds of certificates need neither.

- If certbot has a valid certificate for the host name already, it is used and nothing is requested.
- Otherwise certbot proves the host name on port 80: it listens there itself, or it writes to the directory of your web server.
- The wizard installs `/etc/letsencrypt/renewal-hooks/deploy/gostfix-<8 characters>`. After a renewal certbot runs it,
  it copies the certificate to `certs/`, and gostfix and postfix use it within a minute. If you choose another kind of certificate later, the hook is removed.

## Behind a web server

If nginx or another web server has port 443 already, choose "Through a web server of this machine". gostfix is only open on the
address and port you enter then, by default `127.0.0.1:65200`, with HTTPS. At the end the wizard prints a `server` block for nginx.
It never changes the web server itself.

## Existing data directory

If the directory already has an installation, the wizard checks its configuration and components, shows a summary with
everything that is missing or broken, and asks what to do:

- keep it: nothing is changed or stopped
- update gostfix, if the source is another version than the installed one, see below
- restore what is missing: only missing and broken files are written again, your own changes in the other files stay.
  If the stored answers of the wizard are lost, it asks all questions again and writes all files
- change the settings: asks all questions again, with the current settings as defaults
- update MongoDB, if the container has an older version than new installations get, see below
- go back to the version or the settings before, see below
- take over an installation that was made without the wizard, see below
- create a new clean installation

Everything except keeping it stops the mail server and makes a backup first, next to the data directory, for example
`gostfix-data-2026-12-22-153000-backup`. For a clean installation the old directory is renamed, otherwise it is copied,
which needs time and as much free space again. The wizard never deletes backups. They contain mail, passwords and private keys,
and an existing MongoDB server is not part of them.

To go back to a backup by hand, run `docker compose down` in the data directory, move the directory away, rename the backup
to its name and run `docker compose up -d --wait` there. If the directory or a part of it is a mount point, leave that
in its place and replace its content instead, as root with `cp -a`. The image `gostfix:local` has to be the one of that time.

Lost mail, a lost database and a lost password of the MongoDB container can't be restored by the wizard, only from a backup.
Only one installation per machine is possible: another one with a different data directory is stopped too.

## Take over an installation without the wizard

If the data directory has a `compose.yaml` with the service `gostfix` that you wrote yourself, the wizard can make it a normal
installation. Then updates work as described below.

It reads the settings from the files and shows them as defaults: addresses, ports, database, certificate. Settings that it doesn't
have, like networks, log limits and more services, move to `compose.override.yaml`. That file is yours, the wizard never changes it
later. The users in the database and their passwords stay. If something fails, or with "Go back" in the menu, your own `compose.yaml`
runs again.

`config/`, `mail/`, `queue/` and `db/` have to be in the data directory, the wizard says so if they aren't. Containers and networks
of the old compose project are removed, the new one is called `gostfix`.

## Update

Update the source, then start the wizard in it and choose "Update gostfix":

```
git pull
go run ./gostfixwizard
```

It shows the installed version and the one of the source, and what is going to happen, before it changes anything. The new image
is built while the mail server still runs. Then the server is stopped, the data is copied, converted if its format changed, and the
new version is started. Mail, users, mailboxes, settings, passwords and certificates stay.

A version is shown with its git commit, for example `0.1.0 alpha (448372887f6b)`. A "+" after the commit means that the source had
changes that weren't committed. The wizard also tells which one is newer:

- "This source is newer by 3 commits": a usual update.
- The installed gostfix has commits that this source lacks: the menu says "Replace gostfix by" instead of "Update gostfix to", because
  an older version would replace a newer one, or one from another branch.
- It isn't known which one is newer: the source doesn't have the installed commit, or its history is incomplete. `git fetch` may help, in a
  shallow clone `git fetch --unshallow`.

The wizard asks the program in the new image for its version before the server is stopped, and checks after the start that the server
runs with exactly this image. If it says that compose starts another image, look for a `compose.override.yaml` in the data directory and
for the variable `COMPOSE_FILE`.

If something fails, the wizard offers to go back at once. After a successful update "Go back" in the menu does it later, one
version back:

- If both versions use the same data format and database, mail that arrived since then stays.
- Otherwise files and database have to go back together: newer mail is only in the renamed data directory then. An existing
  MongoDB server isn't in the backup, so you need your own one of it. The wizard stops the mail server and then asks for it, before
  an update that converts the data and before it uses a database for the first time. It waits until you made the backup, and no mail
  is received meanwhile: only then database and files fit together. To go back, the wizard stops the server too, and then waits until
  you restored that backup.

If the data directory or a part of it, for example `mail/`, is a mount point, the wizard can't replace it as a whole. In the second
case it tells you the commands to go back by hand.

An older gostfix refuses data that a newer one converted: neither gostfix nor postfix starts, the log tells why.

Files in `config/` and `compose.yaml` that you changed by hand stay. If the new version needs other content, it is written next to
yours, for example as `config/main.cf.new`. A file that doesn't work any more, or that has to change because you answered something
else, is replaced: the wizard says so before it asks, and yours is in the backup.

### MongoDB

Updating gostfix never changes the version of MongoDB. If the container has MongoDB 7 or 8, the menu has "Update MongoDB" for
that, once gostfix is up to date enough to check the data and nothing is missing or broken. An existing MongoDB server is yours to
update.

The wizard downloads the images while the mail server runs. Then it stops the server, makes a backup, and starts one version
after the other, because MongoDB can't skip some of them. For each it checks that no documents are missing and that gostfix can
read the data, before the data is changed for that version. Mail that arrives meanwhile is delivered later by its sender.

- If something fails, the wizard offers to go back at once. "Go back" in the menu does it later.
- Going back always restores database and mail files of the backup together: mail and changes since then are only in the renamed
  data directory.
- If the update is interrupted, start the wizard again: it offers to finish the update or to go back.

Only the official image with a version, like `mongo:8`, is updated. Don't change the version in `compose.yaml` by hand: MongoDB
refuses to start if a version was skipped.

If `compose.yaml` and `gostfixwizard.json` are both lost, the wizard can't know the version and assumes MongoDB 8. If it doesn't
start afterwards, nothing is damaged: answer no when the wizard offers to go back, set the image of the service `mongo` in
`compose.yaml` to the right version, for example `mongo:9.0`, and run the wizard again.

## Version

Signed-in users see the version with its commit in the web interface, the login page has only the number. On the server:

```
docker compose run --rm --no-deps gostfix manage version   # in the data directory
go run ./gostfixwizard -version                            # in the source, without the commit
```

If gostfix runs without a container, `gostfix -version` and `gostfixmanage version` do the same. With `-json` after it the answer is JSON.

## Options

| Flag | |
| --- | --- |
| `-no-start` | only write the files and print the commands that start the server, not possible for an update, taking over or going back |
| `-accessible` | plain prompts instead of full screen forms |
| `-source DIR` | gostfix source directory, if it isn't the current one |
| `-version` | print the version of the wizard and exit |

Before you start:

- `mail.example.com` needs an A record and `example.com` an MX record that points to it
- ports 25, 587 and the one of the web interface must be free, the wizard checks that. They have to be reachable from outside, except
  587 if you close it, and the one of the web interface behind a web server
- Let's Encrypt needs certbot on this machine, `sudo` for the wizard, and port 80 reachable: free if certbot listens there itself,
  otherwise answered by your web server. If certbot has the certificate already, port 80 only matters for its renewal
- an existing MongoDB server on the same machine has to accept connections from the Docker network, not only from `127.0.0.1`

Manage users and mailboxes in the data directory:

```
docker compose run --rm gostfix manage user add bob@example.com
docker compose run --rm gostfix manage email add bob@example.com info@example.com
```

Every address can send mail. To let one only receive, and to allow it again:

```
docker compose run --rm gostfix manage email forbid-sending bob@example.com info@example.com
docker compose run --rm gostfix manage email allow-sending bob@example.com info@example.com
```

Users can change this for their own addresses in the settings of the web interface, too, so it doesn't lock anybody out.

A running gostfix with LMTP needs no restart. With mailbox files (see "Delivery") run `docker compose restart gostfix` afterwards.

Back up the whole data directory. `secrets/` contains the MongoDB password and `certs/` the private key.

An installation of an older version may have a certbot container. The next update removes it and uses the certbot of this machine;
the wizard asks for the contact e-mail again. `letsencrypt/` in the data directory is only needed to go back then.

# Configuration

`mailbox_mode` in `main.ini` is `single` (one mailbox per account) or `multiple` (default). `tls_cert` and `tls_key` in the
section `[web]` turn on HTTPS, then no reverse proxy is needed. `mailbox_encryption` is `allowed` (default) or `forbidden`, see
"Encrypted mailboxes".

## Delivery

`virtual_transport` in the `main.cf` of postfix selects how new mail gets to gostfix. gostfix reads it there at the start, so there
is no second setting that has to fit. Restart both after a change.

| `virtual_transport` | |
| --- | --- |
| `lmtp:inet:127.0.0.1:65202` | gostfix takes the mail directly and confirms it after the database has stored it. There is no mailbox file. Any free port works, gostfix listens on it. It doesn't start if the address is on another host. |
| `gostfix:` or anything else | The program `transport` appends the mail to a file in `virtual_mailbox_base`. gostfix empties it after the database has stored everything in it. |

gostfix doesn't look at `transport_maps`: LMTP for single domains or addresses needs `virtual_transport`, too.

The port of the SASL server comes from `smtpd_sasl_path` (default 65201). `sasl_port` in `main.ini` isn't used any more.

New installations of the wizard use LMTP. Existing ones keep mailbox files until you choose the other way with "change the settings".
Mail that is still in mailbox files then is stored too, and the files are removed.

If the database isn't available, no mail is lost. With LMTP it waits in the queue of postfix, which repeats the delivery for 5 days
and then tells the sender. With mailbox files it stays there. Until it is delivered, the mail is readable on the disk: the
queue for root and postfix, a mailbox file for every user who can enter the data directory. Attachments are always stored as files.

Without the wizard, LMTP needs these lines in `main.cf`, because postfix breaks long lines otherwise:

```
virtual_transport = lmtp:inet:127.0.0.1:65202
lmtp_line_length_limit = 0
lmtp_destination_concurrency_limit = 2
```

## Senders

Users can only send with their own addresses. Postfix asks the map in `virtual_mailbox_maps` for the login of an address, so `main.cf`
needs the same map again:

```
smtpd_sender_login_maps = lmdb:/postfix/vmailbox
```

Without it postfix refuses all mail that users send ("not owned by user"), and gostfix warns in its log at the start. gostfix writes the
map: it compares it with the database at the start and every minute, and corrects what is different. So changes that somebody else
makes in the map don't stay. An older gostfix doesn't know addresses that only receive, they can send again after going back to it.

## Encrypted mailboxes

Users can encrypt each of their mailboxes in the settings of the web interface, under Security. It is off until they turn it on.
Whoever gets the database, the attachments or a backup then can't read the texts and attachments of these mails without the password
of the user. Existing mails are encrypted in the background, and decrypted again if the user turns it off.

- **Without the password and the recovery key these mails are lost**, the administrator can't help. The recovery key is shown once,
  when the first mailbox is encrypted. A new one can be made in the settings.
- Sender, recipients, subject, date, folder, read state, the names of attachments and the headers that link replies stay readable.
- The search of the web interface finds these mails only by sender, recipients and subject.
- Old backups and traces on the disk keep the mails as they were. New mail is readable in the queue of postfix, and in mailbox files,
  until it is stored.
- It doesn't protect from somebody who controls the running server: gostfix sees new mail when it arrives, and passwords at the login.
- The encryption is only as good as the password.

`mailbox_encryption = forbidden` in `main.ini` keeps users from encrypting more mailboxes, the wizard asks for it. Mailboxes that
are encrypted already stay encrypted, and their users can turn it off.

`gostfixmanage` refuses to set another password for a user with encrypted mailboxes, because it can't open the keys without the
old one. `-lock-mails` sets it anyway:

```
docker compose run --rm gostfix manage user add bob@example.com -update-existing -lock-mails
```

The user signs in with the new password and enters the recovery key in the settings under Security, until then the encrypted mails
stay locked. If the recovery key is lost too, the encryption can still be turned off for new mail, the old texts and attachments
stay unreadable.

An older gostfix refuses the data of this version, also if nobody encrypts a mailbox. The update changes no texts
and attachments. It converts the folder and trash marks of mails that gostfix stored before August 2020.
Without gostfixwizard, stop gostfix, back up database and data directory together, and run `gostfixmanage migrate` once after the update.

## Own theme

The web interface has a light and a dark theme, everybody chooses in the settings under Appearance. All colors, shapes, sizes and
icons are in the first part of `web/css/gostfix.css`. For an own theme add one block there with the values that differ from the
light one:

```css
[data-theme=ocean] {
    --name: 'Ocean';
    --color-action: #1565a8;
    --color-action-hover: #0f4c80;
    --color-hover: #edf5fc;
    --color-selected: #d6e8f7;
}
```

The settings offer it after the next start of gostfix. In a container the image has to be built again, see [Update](#update).

# Nginx

Only needed if gostfix runs without `tls_cert`.

```
    listen 443 ssl http2;
    server_name mail.example.com;
    client_max_body_size 40m;

    # The pages
    location / {
        proxy_pass http://localhost:65200;
        # gostfix refuses forms that seem to come from another website
        proxy_set_header Host $host;
        # The session cookie is only sent with HTTPS then
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # The API, with grpcs:// if gostfix has tls_cert
    location /gostfix.v1. {
        grpc_pass grpc://localhost:65200;
        grpc_set_header Host $host;
        grpc_set_header X-Forwarded-Proto $scheme;
        # Live updates are open as long as the page
        grpc_read_timeout 5m;
    }

    # SSL configuration
    ssl_certificate /path/to/cert.pem;
    ssl_certificate_key /path/to/privkey.pem;
```

Older configurations, with a block for `notifierSubscribe`, still work for the browser. Without `client_max_body_size` nginx refuses mails
with more than 1 MiB. Other programs need the block for the API.

# API

The web interface talks to gostfix with gRPC-Web, other programs can use the same methods with plain gRPC on the same port. They are
described in [api.proto](api/gostfix/v1/api.proto). A program needs the session cookie of a browser for now, there is no sign-in for
programs yet.
