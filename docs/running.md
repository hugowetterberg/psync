# Running psync

Operating a daemon: where it keeps its files, its logs, pairing, the peer
listener, watching, git repositories and upgrades. Installation is in the
[README](../README.md); how the pieces fit is in
[architecture.md](architecture.md); what each boundary protects is in
[security.md](security.md).

`psync` is both the daemon and the command line. It is pure Go, so a
static binary built with `CGO_ENABLED=0` runs on any Linux machine. git is
a runtime dependency of the daemon: it syncs repositories by running
`git`, found on `PATH` or named with `psync daemon --git` (`PSYNC_GIT`).
Without git the daemon runs, logs that git-aware sync is off, and syncs
files only.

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
  `0700`. It holds the database `psync.db`, the lock file `psync.lock`,
  `backups/`, and the machine's identity: the private key `identity.key`
  (mode `0600`) and its self-signed certificate `identity.crt`. Override
  with `--state-dir` or `PSYNC_STATE_DIR`.
- **Configuration**: `~/.config/psync`. Override with `--config-dir` or
  `PSYNC_CONFIG_DIR`.
- **Local API socket**: `$XDG_RUNTIME_DIR/psync/psync.sock`, or
  `psync.sock` in the state directory when there is no runtime directory.
  Override with `--socket` or `PSYNC_SOCKET`.

Only one daemon can use a state directory at a time.

`psync info` asks the running daemon for its version, directories, schema
version, and its peer identity: name, fingerprint, peer address and
protocol versions.

## Pairing machines

Each machine is identified by a fingerprint, the SHA-256 of its
certificate's public key, shown by `psync info` in blocks of four
characters. Losing `identity.key` gives the machine a new identity, and
its peers have to pair with it again.

Pairing is mutual and needs both machines. On machine A:

```
psync peer add 192.168.1.20 laptop.tailnet.ts.net
```

`add` takes one or more addresses (LAN IPs, Tailscale IPs or MagicDNS
names, with an optional `:port`, default 8486), connects to the first that
answers, and shows the fingerprint it presents. Compare it with `psync info`
on B, or pass it with `--id` to have it checked, then confirm. A pins that
fingerprint, approves B, and sends B a pairing request. On B:

```
psync peer list
psync peer accept <id>
```

`accept` takes the ID or any unique prefix of four characters or more, as
`peer list` shows it. Once B accepts, the two machines exchange their
addresses and remember the one that worked; `peer list` shows them as
`paired`.

`add` and `accept` approve a peer, and an approved peer can run code as you
(it can write git hooks and configuration), so both ask for confirmation
and refuse to run unless standard input is a terminal. An agent's shell has
no terminal. This is a speed bump for a process running as you, not a wall:
it cannot tell a person from a program that allocates a terminal.

`psync peer forget <id>` removes a peer or declines a pending request. A
forgotten peer that still has this machine approved asks to pair again on
its next connection, which shows as a new pending request.

A headless machine is administered from another machine once it has
granted that machine admin with `psync peer grant-admin`; see
[remote-admin.md](remote-admin.md).

### The peer listener

The daemon listens for peers on `:8486`, every interface, so a Tailscale
address that appears after startup works without a restart. Override it
with `psync daemon --peer-addr` or `PSYNC_PEER_ADDR`. Peers are told the
listener's interface addresses (loopback and link-local excluded); replace
that list with `--peer-announce` or `PSYNC_PEER_ANNOUNCE` when they can only
reach this machine through an address it doesn't have, such as a port
forward. `--name` or `PSYNC_NAME` sets the name peers see, by default the
host name.

The listener speaks HTTP/2 over TLS 1.3 and accepts any client certificate,
so that an unknown machine can ask to pair. An unknown certificate can only
reach the pairing request, which is rate limited per source address and in
total, and refused once 16 requests are pending. A request not accepted
within 7 days is dropped when the next one arrives. Everything else
requires a peer approved on this machine, checked on every call (see
[security.md](security.md#the-peer-listener)).

### Protocol versions

Each daemon speaks a range of peer protocol versions, and two peers use the
highest version both speak. When the ranges don't overlap, pairing still
works but nothing else does, and `psync peer list` shows the peer as
needing an upgrade, saying which side is behind.

## Agents (MCP)

The daemon serves MCP on `http://127.0.0.1:8485/mcp`, loopback only. Add
it to Claude Code with nothing but the URL:

```
claude mcp add --transport http psync http://127.0.0.1:8485/mcp
```

`--mcp-addr` or `PSYNC_MCP_ADDR` moves it to another loopback address. An
agent that has finished calls `sync_status` with its working directory to
have its changes picked up and see that every online peer has them. See
[mcp.md](mcp.md) for the tools.

## Watching and activity states

Each project in a parent folder is active, inactive or dormant. Active
projects are watched with inotify, one watch per directory; resting ones
(inactive and dormant) keep two watches, on the project root and its
`.git`, and are otherwise scanned on a schedule. State changes are logged
as `project active` (with a `REASON` field) and `project resting`:

```
journalctl --user -u psync PROJECT=<name>
```

inotify watches are limited per user by `fs.inotify.max_user_watches`,
and shared with editors and every other program. psync uses at most half
of the limit. When a project needs more, or the kernel refuses a watch
with `ENOSPC`, the rest of that project is polled every 5 minutes instead,
and `watch limit reached` is logged. Raising the limit helps:

```
sudo sysctl fs.inotify.max_user_watches=524288
```

(and the same line in `/etc/sysctl.d/` to keep it).

## Git repositories

A repository in a project is synced with git's own means rather than as
files: commits, branches, tags and stashes made on one machine appear on
the others, and `git gc` on one machine changes nothing anywhere else.
[git-sync.md](git-sync.md) has the details. What to know when using it:

- The checked-out branch follows too, since the working tree does. After
  a commit on one machine, `git status` on the others is clean.
- The index is each machine's own. Changes staged on one machine are not
  staged on the others, and are unstaged where a peer's commit moves the
  checked-out branch.
- When two machines commit on the same branch before they have synced,
  the newer commit stays on the branch, and the other is kept at
  `refs/psync-conflict/<peer ID>/<branch>`. It shows in `git log --all`.
  Merge or rebase it, then delete the ref with `git update-ref -d`.
- A lock file left behind by a git command that died (`index.lock`,
  `refs/heads/main.lock`) blocks syncing that repository. psync logs it
  once it is 15 minutes old and never removes it; remove it yourself.
- Repositories that use the reftable ref format are not synced, and are
  logged as unsupported.
- An approved peer can write a repository's `config` and `hooks`, which
  is code execution as you. That is inherent in syncing repositories, and
  it is why pairing needs a confirmation on both machines.

## Upgrades and the database schema

The daemon migrates its database when it starts; there is no separate
migration step (see [architecture.md](architecture.md#migrations) for
why). Before it changes an
existing database, it writes a copy with SQLite's `VACUUM INTO` to
`<state>/backups/psync-<time>-before-<migration>.db`, and keeps the five
newest copies. To roll back a release, stop the daemon, install the older
binary, and copy the backup taken before the upgrade over `psync.db`
(removing `psync.db-wal` and `psync.db-shm`).

A daemon refuses to open a database that a newer psync has migrated, and
exits with status 3 rather than guess at a schema it doesn't know. Install
the newer binary again, or restore a backup.

Losing the database means a first sync again (see
[first-sync.md](first-sync.md)).
