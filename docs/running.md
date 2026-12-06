# Running psync

`psync` is both the daemon and the command line. It is pure Go, so a
static binary built with `CGO_ENABLED=0` runs on any Linux machine. git is
a runtime dependency of the daemon.

## As a systemd user unit

The daemon runs as a systemd user unit, so it runs as you and stops only
with your user manager. Install the binary, then the unit:

```
go install ./cmd/psync    # from a checkout, or copy a release binary
psync systemd unit > ~/.config/systemd/user/psync.service
systemctl --user daemon-reload
systemctl --user enable --now psync
```

`psync systemd unit` writes the path of the binary that ran it into
`ExecStart`; pass `--exec` to name another. Global location flags given to
it (`--state-dir`, `--config-dir`, `--socket`) are written into the unit
too.

The unit is `Type=notify`, so `systemctl --user start psync` returns once
the database is migrated and the local API is listening. It restarts on
failure, except when the daemon exits with status 3 because the database
was written by a newer psync (see below).

### Headless machines

A user unit normally runs only while you are logged in. On a machine
without a desktop session, let it run regardless:

```
loginctl enable-linger
```

That needs no root when you run it for yourself. It also gives you a
`$XDG_RUNTIME_DIR` at boot, where the local API socket lives.

## Logs

The daemon logs to journald:

```
journalctl --user -u psync -f
```

Each log attribute is a journal field, so entries can be filtered, for
example `journalctl --user -u psync MIGRATION=20261206150000_meta`.

Outside systemd, `psync daemon` logs text to stderr. `--log-format`
(`auto`, `journal`, `text`, `json`) and `--log-level` (`debug`, `info`,
`warn`, `error`) override that, also as `PSYNC_LOG_FORMAT` and
`PSYNC_LOG_LEVEL`.

## Files

- **State**: `$XDG_STATE_HOME/psync`, or `~/.local/state/psync`, mode
  `0700`. It holds the database `psync.db`, the lock file `psync.lock`, and
  `backups/`. Override with `--state-dir` or `PSYNC_STATE_DIR`.
- **Configuration**: `~/.config/psync`. Override with `--config-dir` or
  `PSYNC_CONFIG_DIR`.
- **Local API socket**: `$XDG_RUNTIME_DIR/psync/psync.sock`, or
  `psync.sock` in the state directory when there is no runtime directory.
  Override with `--socket` or `PSYNC_SOCKET`.

Only one daemon can use a state directory at a time.

`psync info` asks the running daemon for its version, directories and
schema version.

## Upgrades and the database schema

The daemon migrates its database when it starts. Before it changes an
existing database, it writes a copy with SQLite's `VACUUM INTO` to
`<state>/backups/psync-<time>-before-<migration>.db`, and keeps the five
newest copies. To roll back a release, stop the daemon, install the older
binary, and copy the backup taken before the upgrade over `psync.db`
(removing `psync.db-wal` and `psync.db-shm`).

A daemon refuses to open a database that a newer psync has migrated, and
exits with status 3 rather than guess at a schema it doesn't know. Install
the newer binary again, or restore a backup.

Losing the database means a first sync again.
