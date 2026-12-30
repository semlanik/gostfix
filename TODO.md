# TODO

## gostfixwizard

- [x] **Check an existing data directory after step 1.** If the chosen data directory already exists:
  - read it and show a message that an existing installation was found
  - verify that the configuration is valid and complete, and that all components are present
  - show a summary of the settings and of everything missing or broken
  - offer a choice:
    - keep it: show the summary and exit normally, without changes and without a backup
    - restore what is missing: back up first
    - create a new clean one: back up first
  - the backup is a directory next to the data directory, with the date and a backup suffix in its name, for example
    `gostfix-data-2026-12-22-153000-backup`

- [x] **Update gostfix without breaking existing data.** The wizard should be able to update an existing installation to a
  newer gostfix, and mail, users, mailboxes, settings, passwords and certificates have to survive it.

  What it does:
  - Show the installed and the new version, and ask before anything is changed.
  - Back up first, the same way as for an existing data directory (see above).
  - Keep the previous image and go back to it, together with the backup, if the new version doesn't start or work.
  - The database and the files in the data directory need a version, so that changes of their format can be migrated and
    an older gostfix refuses newer data.
  - Generated configuration files are written again: changes made by hand must not get lost silently.

- [x] **Update MongoDB.** It can only be updated one major version at a time, so this is a separate step in the menu, with
  a backup and a way back.

- [x] **Version with the git commit.** Programs, web interface and images know the commit they were built from. The wizard checks that
  the new image has the right one, that the server runs with it, and tells whether a source is newer or older.

- [ ] **Remember the answers of an interrupted installation.** Found in the manual tests: whoever cancels the wizard, or a slow
  build, has to enter everything again.
  - Store the answers in a file in `/tmp` while the wizard runs, **except the passwords**.
  - The next start suggests them as defaults in the respective fields, so that pressing "tab" is enough. This includes the data
    directory in the first step.
  - Remove the file once the installation was successful.

  To consider:
  - `/tmp` is shared: the file has to belong to the user, be readable only by them, and never be followed through a link.
  - The answers have to be stored after each step, not only at the end, because Ctrl+C can come at any time.
  - "Create a new clean installation" starts with the defaults today. After an interrupted installation it should suggest the
    stored answers too.
  - Passwords are asked again, and the wizard should say so.

- [ ] **Install and update without questions.** Command line arguments, a configuration file, or both, so that an
  installation or an update runs without going through the wizard, for example in a script.
  - Every answer of the forms can be given: data directory, domain, ports, MongoDB, mailbox mode, delivery, user and certificate.
  - The action can be given too: install, update, restore, change the settings, go back, update MongoDB.

  To consider:
  - Passwords don't belong in arguments, because other users can see them in the process list. Read them from a file, the
    environment or the standard input.
  - Arguments win over the configuration file, and the file over the stored answers of an existing installation.
  - The same checks as in the forms. A missing or wrong value ends with an error that names it, never with a question.
  - Confirmations need an explicit argument like `-yes`. Risky steps, such as an older version or a clean installation, need
    their own.
  - Exit codes that a script can tell apart: done, nothing to do, refused, failed and went back.
  - The file could have the same format as the answers of an interrupted installation (see above).

- [x] **Update the Go driver of MongoDB to 2.x.** MongoDB doesn't list the driver 1.17 as tested with MongoDB 9.0, which new
  installations use. The stored data stays the same, so an older gostfix still reads it.

## Mail storage

- [x] **Store the mails of a mailbox encrypted, if its user wants it.** Whoever gets the database, the files or a backup
  can't read their texts and attachments without the password of the user. The idea: every mailbox has a certificate that is
  locked with the password.

  How it is done:
  - A key pair (X25519) instead of a certificate, because nobody has to check an issuer or an expiry date. The public key
    encrypts new mails at the delivery, when no password is known. The private key is stored locked.
  - Each encrypted mailbox has its own key pair, so that the encryption is turned on and off **per mailbox, not per user**.
    The private keys are locked with one key of the account, and only that one is locked with the password: one login opens
    all mailboxes, and one recovery key is enough.
  - The password doesn't lock the key directly, but through Argon2id **with a random salt**. The salt is stored next to the
    locked key and nobody has to know or enter it. Without it, equal passwords give equal keys, and passwords can be guessed
    for all users at once.
  - One salt per account is enough, new with every password. A salt per mailbox adds no security while one password opens all
    mailboxes: whoever guesses it for one mailbox has it for all. It is needed if mailboxes get passwords of their own.
  - **Only the texts and the attachments are encrypted, not the mail headers.** Sender, recipients, subject and date stay
    readable, and so do the names, types and ids of attachments. The mail list and the counters work as today and need no key.
  - Each mail and each attachment has its own random key, which is encrypted with the public key. A new password locks only
    the key of the account again, the mails stay as they are.
  - A recovery key that the user gets once, because a forgotten password means that all encrypted texts and attachments are lost.
  - **A setting for each mailbox in the web interface** turns the encryption on and off. The settings page already asks for
    the current password, which is needed for both:
    - On: create the key pair, encrypt new mails from now on and the existing ones in the background. The first mailbox also
      creates the key of the account and shows the recovery key.
    - Off: store new mails as today and decrypt the existing ones in the background. The key pair is removed only after the
      last mail is decrypted.
    - The page shows the state of each mailbox: off, on, or how many mails are still to be changed.
  - **A popup explains the consequences and asks for confirmation** before anything is changed. Cancel is the default.
    - On: without the password and the recovery key the texts and attachments of this mailbox are lost, and the
      administrator can't help. Sender, recipients, **subject**, date, folder, read state and the **names of attachments**
      stay readable, and so do old backups and the copies that others have.
    - Off: the texts and attachments of all mails of this mailbox become readable for whoever gets the database, the
      files or a new backup.
    - Both name the mailbox and the number of its mails, and say that the change takes a while.
  - It is off by default, also for new users and new mailboxes. The administrator may forbid it for the server,
    with a key in `main.ini` that the wizard and the administrator UI know too. The settings page then says that it isn't
    available.

  Decisions:
  - The server keeps the key of a user in memory as long as they are logged in. A restart needs a new login, but that was so before:
    the web server signs its cookies with a key that is new at every start.
  - Setting a password without the old one makes the mails unreadable. `gostfixmanage user add -update-existing` refuses it, the
    option `-lock-mails` sets it anyway. The user enters the recovery key in the settings then.
  - Encrypted and readable mails exist side by side, so each mail has a mark, and encrypted attachments have the suffix `.sealed`.
    Changing them continues after a restart. Decrypting needs the private key, so it may have to wait for the next login.
  - An update changes no mails, because the encryption is off until the user turns it on. The data still has a new format (2), so
    that an older gostfix refuses it.
  - When the administrator forbids it, nobody can turn it on anymore. Who has it on keeps it and can turn it off, because the mails
    can't be decrypted without the password.
  - Encrypted attachments are decrypted by the web server while they are sent.
  - The stored password hash can be used to guess weak passwords, so the encryption is only as good as the password.
  - Old backups keep the readable mails.
  - It doesn't protect from someone who controls the running server: they see new mails at the delivery and passwords at the
    login. Only decryption in the browser would keep the stored mails from the server, with much more work.

## Web interface

- [x] **Fix the button styles in the encryption popups.** At least the round corners are missing.
  - The buttons in `web/templates/settings.html` lack the class `materialLevel1`, which has the corners.
  - They are `<button>` elements, so they don't inherit the font of the page either.

- [x] **"Empty trash" button in the toolbar of the Trash folder.** After a confirmation it deletes all mails in the trash of the
  mailbox with their attachments, not only those on the page. If the trash changes before the confirmation, nothing is deleted.
  Attachments that can't be removed from the disk are remembered in the database and tried again every hour.

- [x] **One kind of trash.** Mails of databases from before August 2020 were in the trash because of their folder, or had no mark at
  all. The update converts them (data format 3), and nothing else has to know them anymore. Restored, they are in the inbox: nobody
  knows where they were before.
  - The wizard does it with the update, and when it uses a database for the first time.
  - It asks for the backup of an external database after the server is stopped, and the same way for restoring it.

- [x] **Show "Folder is empty" in empty folders.**

- [x] **Error toasts for failures, like an unsuccessful login.** A failed login, a failed change of the read state and a failed check of
  the name in the registration show a toast. Errors stay for 5 seconds, and a second toast isn't hidden by the timer of the first.

- [x] **Search in all mails, and a filter for the current folder.** The field above the list searches in the open folder, or in all
  folders of the mailbox but the trash. A mail is found if sender, recipients, subject or text have every word, also as a part of a word.
  - Of encrypted mails only sender, recipients and subject are searched, also while the keys are open.
  - MongoDB reads all mails of the folder or the mailbox for it, and stops after 20 seconds.
  - Attachments and their names aren't searched, and a search is only in one mailbox.

- [x] **Reply, with nice mail chaining.** "Reply" and "Reply all" in an opened mail quote its text, and other mail programs show the
  answer in the same conversation. The form for mails has a field Cc.
  - `Message-ID`, `In-Reply-To`, `References` and `Reply-To` are stored now, readable in encrypted mailboxes, too. Sent mails get a
    `Message-ID`. The data format stays the same.
  - Replies to mails from before the update have no link to them: their headers weren't stored, and they can't be parsed again.
  - gostfix itself doesn't show conversations yet, but it stores what is needed for it.

- [ ] **Forward, with nice mail chaining.** The headers of replies can be used for it.

- [ ] **Two-factor authentication with OTP and FIDO.** One-time codes of an authenticator app (TOTP), and security keys or
  passkeys (FIDO2/WebAuthn).

  To consider:
  - Mail programs sign in on port 587 with only a password. Without app passwords the second factor doesn't protect sending.
  - A lost phone or key: backup codes for the user, and a reset with `gostfixmanage`.
  - The keys of encrypted mailboxes are opened with the password, so a sign-in with only a passkey can't open these mails.
  - WebAuthn needs HTTPS and is bound to the host name of the web interface.

- [x] **Migrate the communication between web UI and backend to HTTP/2 and gRPC.** The pages call the API in
  `api/gostfix/v1/api.proto` with gRPC-Web, other programs can call it with plain gRPC on the same port. nginx passes both on.

- [ ] **Sign-in for programs.** The API only knows the session cookie of a browser. A separate Android app needs a way to sign in, and
  users a way to see and end the sessions of their programs.

## Spam

- [ ] **Spam filter between postfix and gostfix.** Mails are checked and marked as spam automatically.

- [x] **Spam folder that shows the mails marked as spam.** Users mark mails with a button in the list, in the toolbar or in the opened mail,
  and take the mark away in the folder.
  - Spam is a mark like the one for the trash (data format 4): without it a mail is in its old folder again. The update adds the mark to
    all mails, and nothing marks new ones automatically yet.
  - A mail with both marks is only in the trash, where the list shows that it is spam. Sent mails in the trash have a label, too.
  - Sent mails can't be marked in the web interface. A search in all mails also finds spam.

## Server

- [ ] **Find out why the service hangs, and look for the root cause.**

  Found by reading the code, none of it is confirmed as the cause:
  - Live updates stop in the browser: there is one notification channel per mailbox, so a second tab takes it from the first, and
    closing one tab removes the channel of the other (reproduced in a test, `web/webnotifier.go`). The page never connects again.
  - Most requests to the database have no time limit (`context.Background()` in `db/`). A change of keys or password holds the lock
    `sealing` meanwhile, and all deliveries wait for it.
  - Sending a mail connects to `mydomain:25` without a time limit (`defaultSendMail` in `web/mailbox.go`).
  - The health check only looks whether the ports are open, so a server that hangs counts as healthy.

## Administrator UI

- [ ] **Administrator console.** Track the work of the services, show statistics, and change the settings that can be changed at
  runtime. The settings are listed below.

- [ ] **Check `main.ini` and add the missing configuration to the administrator UI.**

  Today the administrator UI is a stub: `/admin` checks the privilege and answers "Admin panel is not implemented"
  (`web/securezone.go`). So every setting is missing:

  | Section | Key | |
  | --- | --- | --- |
  | | `web_port` | port of the web interface |
  | | `postfix_config` | path of the postfix `main.cf` |
  | | `service_config` | path of the database configuration |
  | | `attachments_path` | directory of the attachments |
  | | `registration_enabled` | registration of new users |
  | | `mailbox_mode` | one or many mailboxes per account |
  | | `mailbox_encryption` | whether users may encrypt their mailboxes |
  | `web` | `session_expire_time` | lifetime of a web session |
  | `web` | `tls_cert`, `tls_key` | HTTPS certificate, only together |

  `service_config`, `mailbox_mode`, `tls_cert` and `tls_key` are also missing in
  `templates/main.ini.default`.

  To consider:
  - Which settings may be changed in the UI, and which are only shown: a wrong port or path can lock the administrator out.
  - Check new values before they are saved, and never show the setup password.
  - The configuration is read once at the start, so a change needs a restart or a reload.
  - The wizard writes `main.ini` again on every run and would undo changes made in the UI.
  - In the container `/config` is mounted read-only, so gostfix can't save changes there now.
  - Nothing in the code gives a user the administrator privilege yet, neither the wizard nor `gostfixmanage`.
