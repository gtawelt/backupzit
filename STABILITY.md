# Stability promise from 1.0

This is the promise the 1.0 release makes. Until 1.0 these rules are the goal; before it, a change may break them if the release notes say so.

## Version numbers

From 1.0 BackupZit uses [semantic versioning](https://semver.org/): `MAJOR.MINOR.PATCH`.

- **PATCH** (1.2.3 → 1.2.4): bug and security fixes only.
- **MINOR** (1.2 → 1.3): new features; nothing that worked stops working.
- **MAJOR** (1 → 2): the only release that may remove a feature, raise the repository format or drop support for old agents. It is announced one minor release ahead.

## Backups stay readable

- **Repository format 1** (`FormatVersion` in `internal/repo/repository.go`) stays readable and writable by every 1.x release, with no conversion. A new format is introduced only in a new major version, an older format stays readable there, and `internal/e2e/compat_test.go` proves it with repositories written by released versions (`internal/e2e/testdata/compat`). **Every minor release adds a fixture of itself there.**
- Backups made by 1.0 can be restored with every later 1.x version and with the recovery media of that version, with the recovery key and without the console.
- A release that would write something an older 1.x reader cannot open must not be published within 1.x.

## Console, agents and database

- **Database migrations only go forward.** They are never edited after a release; a change is a new numbered file in `internal/server/migrations`.
- **Going back to an older console is a restore, not a downgrade.** An older console refuses to start on a database that a newer version migrated (it names the unknown step), so it cannot damage data. To go back, restore the copy made before the update: automatic when an update fails to start, `--restore-pre-upgrade` in the container image, otherwise the console backup (`--restore-console`, see *Updating BackupZit* in the guide).
- **Agents and console:** a console works with agents of the same minor version and the one before. Agents update from their console, never to an older version than their own.
- Settings, jobs and schedules of a 1.x console keep working after every 1.x update. A removed or renamed setting is migrated, not dropped.

## Updates and support

- Security and data-loss fixes go into the newest release. The previous minor release gets them too for 3 months after the next minor release came out.
- Every release is signed with the release key (see [RELEASING.md](RELEASING.md)).

## What is not promised

- The look of the console, the text of log lines, the exact wording of the guide.
- Features marked *beta* or listed under *Not supported yet* in the README (for example macOS PostgreSQL/MySQL jobs, shared VHDX).
- Anything on the `testing` update channel.
