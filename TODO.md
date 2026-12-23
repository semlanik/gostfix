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
  - Every answer of the forms can be given: data directory, domain, ports, MongoDB, mailbox mode, user and certificate.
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

- [ ] **Update the Go driver of MongoDB to 2.x.** MongoDB doesn't list the driver 1.17 as tested with MongoDB 9.0, which new
  installations use. Login, delivery, reading, attachments and deleting were tested with both. Version 2 changes the API that
  the whole package `db` uses.

## Administrator UI

- [ ] **Check `main.ini` and add the missing configuration to the administrator UI.**

  Today the administrator UI is a stub: `/admin` checks the privilege and answers "Admin panel is not implemented"
  (`web/securezone.go`). So every setting is missing:

  | Section | Key | |
  | --- | --- | --- |
  | | `web_port` | port of the web interface |
  | | `sasl_port` | port of the SASL server, postfix has to use the same |
  | | `postfix_config` | path of the postfix `main.cf` |
  | | `service_config` | path of the database configuration |
  | | `attachments_path` | directory of the attachments |
  | | `registration_enabled` | registration of new users |
  | | `mailbox_mode` | one or many mailboxes per account |
  | `web` | `session_expire_time` | lifetime of a web session |
  | `web` | `tls_cert`, `tls_key` | HTTPS certificate, only together |
  | `intial_setup` | `enabled`, `password` | initial setup (the section name is misspelled in the code) |

  `service_config`, `mailbox_mode`, `tls_cert`, `tls_key` and `intial_setup` are also missing in
  `templates/main.ini.default`.

  To consider:
  - Which settings may be changed in the UI, and which are only shown: a wrong port or path can lock the administrator out.
  - Check new values before they are saved, and never show the setup password.
  - The configuration is read once at the start, so a change needs a restart or a reload.
  - The wizard writes `main.ini` again on every run and would undo changes made in the UI.
  - In the container `/config` is mounted read-only, so gostfix can't save changes there now.
  - Nothing in the code gives a user the administrator privilege yet, neither the wizard nor `gostfixmanage`.
