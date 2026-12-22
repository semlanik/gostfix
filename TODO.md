# TODO

## gostfixwizard

- [ ] **Check an existing data directory after step 1.** If the chosen data directory already exists:
  - read it and show a message that an existing installation was found
  - verify that the configuration is valid and complete, and that all components are present
  - show a summary of the settings and of everything missing or broken
  - offer a choice:
    - keep it: show the summary and exit normally, without changes and without a backup
    - restore what is missing: back up first
    - create a new clean one: back up first
  - the backup is a directory next to the data directory, with the date and a backup suffix in its name, for example
    `gostfix-data-2026-12-22-153000-backup`

  Today the wizard only looks for its state file, prints one line and uses the stored answers as defaults.

  To consider:
  - For a clean installation the old directory can be renamed to the backup name instead of copied.
  - MongoDB and postfix must be stopped during the backup, otherwise the copy may be inconsistent.
  - `db/`, `queue/` and `letsencrypt/` contain files of container users, so the backup may need to run in a container.
  - The backup contains mail, passwords and private keys: it needs mode 0700, like the data directory.
  - A lost MongoDB password can't be restored by generating a new one: the database keeps the old password.

- [ ] **Update gostfix without breaking existing data.** The wizard should be able to update an existing installation to a
  newer gostfix, and mail, users, mailboxes, settings, passwords and certificates have to survive it.

  Today running the wizard again rebuilds the image from the current source and restarts the containers, without a backup,
  a version check or a way back. The version in `common/version.go` is a fixed `0.1.0 alpha`, the wizard doesn't use it and
  the image is always tagged `gostfix:local`.

  To consider:
  - Show the installed and the new version, and ask before anything is changed.
  - Back up first, the same way as for an existing data directory (see above).
  - Keep the previous image and go back to it, together with the backup, if the new version doesn't start or work.
  - The database and the files in the data directory need a version, so that changes of their format can be migrated and
    an older gostfix refuses newer data.
  - Generated configuration files are written again: changes made by hand must not get lost silently.
  - MongoDB can only be updated one major version at a time, so its update should be a separate step.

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
