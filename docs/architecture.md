# Architecture

The overall picture of psync as it is built: the binaries and the processes
they run, how folders and projects are laid out, how a project's activity
decides how it is watched, the state database, the three APIs, and which
package under `internal/` does what. Start here before changing anything;
the subsystem documents carry the detail.

| Document | What it settles |
| --- | --- |
| [README.md](../README.md) | Installing and first use: requirements, the unit, the app, pairing, ports, MCP. |
| [running.md](running.md) | Operating a daemon: files, logs, pairing, the peer listener, watch limits, upgrades. |
| [security.md](security.md) | The security model: pairing, authorization on each listener, remote admin, MCP. |
| [file-sync.md](file-sync.md) | Working-tree replication, the apply order, crash recovery, conflicts, the trash. |
| [first-sync.md](first-sync.md) | Merging trees that already exist on several machines. |
| [git-sync.md](git-sync.md) | Repository replication. |
| [rules.md](rules.md) | Ignore and demotion rules, large-file approvals, their replication. |
| [status.md](status.md) | What `psync status` and `psync history` report. |
| [mcp.md](mcp.md) | The MCP server and its tools. |
| [remote-admin.md](remote-admin.md) | Administering a peer over the peer connection. |
| [desktop-app.md](desktop-app.md) | The desktop app. |
| [development.md](development.md) | Conventions for working on the code. |

This document does not repeat how each subsystem works; it says where each
one sits and links to it.

## Binaries and processes

| Binary | Built | Runs as | Role |
| --- | --- | --- | --- |
| `psync` | pure Go, `CGO_ENABLED=0` | a systemd user unit (`psync daemon`), and as the CLI | the daemon, and every command that talks to it |
| `psync-app` | cgo, Fyne with GL | a desktop program the user starts | tray icon and window; a client of its own daemon |

**The daemon and the app are separate binaries so that an app crash never
stops syncing**, and so that a headless machine needs no graphics stack.
The app talks only to its own machine's daemon, over the local API on the
unix socket, and reaches a headless peer through that daemon (see
[remote-admin.md](remote-admin.md)). Every CLI command except `daemon` and
`systemd unit` is likewise a client of the local API, so a command needs a
running daemon.

### Inside the daemon

`psync daemon` (`internal/cli`, `runDaemon`) builds a `daemon.Daemon`.
`daemon.Open` does everything that can fail before readiness, in this
order:

1. creates the state and config directories at mode `0700`;
2. takes an exclusive `flock` on `<state>/psync.lock`, so two daemons never
   share a database;
3. opens the SQLite database and runs pending migrations (below);
4. loads or creates the machine identity (`identity.key`, `identity.crt`);
5. builds the subsystems: rule store, scanner, activity manager, peer
   service, file sync, rule sync, git sync (skipped, with a warning, when
   the git binary is missing);
6. runs file sync's crash recovery, **before anything is scanned or
   synced**, so that what a crash left between a rename and its index row
   is not taken for a local edit;
7. binds the local API socket and the MCP listener (the peer listener was
   bound in step 5).

Then the CLI sends systemd `READY=1`, and `Daemon.Serve` starts the long
running goroutines:

```
                         +-----------------------------+
  CLI, psync-app ------> | local API   (unix socket)   | --forward--> peer's /admin
                         +-----------------------------+
  Claude Code ---------> | MCP server  (127.0.0.1:8485)|
                         +-----------------------------+
  other daemons <------> | peer listener (:8486, mTLS) |  + connection loop, every minute:
                         |   PairingService            |    hello, protocol range,
                         |   PeerService (Hello)       |    address exchange
                         |   SyncService      v2       |
                         |   RuleSyncService  v2       |
                         |   GitService       v3       |
                         |   /admin mount     v4       |
                         +-----------------------------+
   activity manager: watcher events, 1-minute tick of the state machine,
                     scheduled scans one at a time, demoted-dir polls
   file sync:        index poll (1 s), dial peers (15 s), hourly chores
                     (trash purge, history pruning, stale partials),
                     first scans of new folders
   rule sync:        follow every paired peer (dial 15 s), tombstone chores
   git sync:         index poll (1 s), watch streams (dial 15 s),
                     retries (30 s), full re-read (10 min)
```

All subsystems share the daemon's one `*sql.DB`. A failure of the local
API, the MCP server, the peer listener, file sync or rule sync stops the
daemon; if the activity manager or git sync stops, that is logged and the
daemon keeps running without it. On
`SIGTERM` the listeners shut down first, then the engines, then the
database is closed.

## Topology

- A **parent folder** is a directory registered with `psync folder add`
  or `join`, with an ID shared between machines and a local path that may
  differ on each.
- Every immediate child directory of a parent folder is a **project**,
  identified across machines by its name. Files lying directly in the
  parent folder are not synced. `.psync`, `.stfolder` and `.stversions`
  are never projects.
- Each parent folder has a `.psync` directory (mode `0700`) holding
  `tmp/`, `conflicts/`, `trash/` and the scanner's `clock` file. Keeping
  them on the tree's own filesystem makes every move into or out of them
  an atomic rename. **A parent folder without `.psync` is never scanned**,
  so an unmounted disk does not turn into deletions.
- **Peers form a full mesh.** Every paired peer that has a parent folder
  gets all of its projects. A peer can opt out of a project locally; the
  others keep it (see [file-sync.md](file-sync.md#opting-out)). It can
  also pause a project, keeping its copy while nothing is exchanged (see
  [file-sync.md](file-sync.md#pausing)).
- There is no discovery: peers are added by address, and tell each other
  their addresses once paired.

## Activity states

How a project's changes are detected depends on how recently it was used.
`internal/activity` owns this; the scanner only scans what it is told to.

| State | Entered | Change detection |
| --- | --- | --- |
| active | on activity | inotify, one watch per directory |
| inactive | after 24 hours without activity | scan hourly for 3 days, then daily |
| dormant | after a week in the inactive state | scan weekly |

Activity is a scan that finds a local change, a watch event, a peer's
change being applied, an agent asking over MCP, or an event on one of a
resting project's two **sentinel watches**, on its root and its `.git`.
Most git commands create a lock in `.git`, so starting git work wakes a
resting project within seconds. **What the sentinels miss is found by the
next scheduled scan**: `git log`, `git diff` or `GIT_OPTIONAL_LOCKS=0`
touch nothing in `.git`, the root watch sees only top-level entries, and a
project whose `.git` is a file has no `.git` sentinel. That is within an
hour for a project used in the last few days, and up to a week for a
dormant one, which is why agents call `sync_status` when they finish.

Scheduled scans run one at a time, at least 10 seconds apart, from a random
offset per project, so they never all start at once.

**The cheap scan** is a stat walk: it compares size, mtime, inode and ctime
with the index, and hashes a file only when they differ, or when its mtime
is at or after the time its index row was written (git's racy-timestamp
rule, timed by the `.psync/clock` file). It is rate limited (64 MiB/s
hashed, 20,000 entries/s), and runs on a locked OS thread in the idle I/O
class, which only the BFQ and mq-deadline schedulers honour; the rate limit
is the throttle that holds everywhere. The exception is a parent folder's
first scan, which has no rate limit, since nothing of the folder syncs
until it is done; it keeps the idle I/O class (see
[first-sync.md](first-sync.md#the-first-scan)).

In an active project, a **demoted directory** gets no watches and is polled
every 5 minutes instead: one a demotion rule matches, one that directly
holds more than 2,000 JSON, XML, YAML or CSV files, or the rest of a
project when watches run out. psync allows itself half of
`fs.inotify.max_user_watches`. psync's own writes are told to the
activity manager before and after the rename, so their events are not
taken for the user's. [running.md](running.md#watching-and-activity-states)
covers the operational side.

## The state database

One SQLite database per machine, `<state>/psync.db`, opened by `db.Open`
through modernc.org/sqlite (pure Go) with WAL, `synchronous=NORMAL`, a 10 s
busy timeout and `BEGIN IMMEDIATE` transactions. The few commits whose loss
in a power cut would be visible to peers (file sync's intent rows, rule
changes) are made with `synchronous=FULL`.

| Tables | Owner | Holds |
| --- | --- | --- |
| `meta`, `schema_migrations` | `db` | facts about the database itself, and the applied migrations |
| `parent_folder`, `project`, `entry`, `index_seq` | `index` | the index of every tree, and the sequence numbers that double as version counters |
| `entry_version`, `intent`, `peer_project`, `project_optout`, `project_pause`, `file_chunk`, `folder_first_scan` | `filesync` | version vectors, apply intents, peers' watermarks, opt-outs, pauses, the chunk index |
| `trash`, `conflict` | `filesync` | records of what `.psync/trash` and `.psync/conflicts` hold |
| `change_history` | `history` | what peers changed in each project, kept 90 days |
| `project_activity` | `activity` | each project's state and last activity |
| `rule`, `rule_history`, `rule_peer` | `rules`, `rulesync` | rules as replicated rows, their history, followers' cursors |
| `git_ref_base`, `git_index_pending` | `gitsync` | the last agreed value of every ref per peer; index rebuilds owed |
| `peer`, `peer_address` | `peering` | peers, pairing state, pinned fingerprints, addresses |
| `admin_grant`, `admin_audit` | `remoteadmin` | admin grants and the audit log |

**Losing the database is a first sync**, not data loss: the trees are
merged by hash again (see [first-sync.md](first-sync.md)).

### Migrations

Migrations are SQL files embedded in the binary
(`internal/db/migrations`), and **the daemon applies them itself at
startup**. That is deliberate: there is one daemon per machine, no replica
to coordinate with, and a separate migration step would leave a headless
machine not syncing until someone logged in. Before it changes an existing
database it writes a `VACUUM INTO` backup to `<state>/backups/` and keeps
the newest five. A database that holds a migration this binary does not
know is refused with exit status 3, which the unit does not restart on.
Applied migrations are recorded as a set, not a version number, so
parallel branches merge without renumbering. Rolling back is in
[running.md](running.md#upgrades-and-the-database-schema); writing a
migration is in [development.md](development.md#migrations).

## The APIs

Three listeners, each with its own audience and its own authorization.
[security.md](security.md) is the authority on what each one lets a caller
do.

### Local API (unix socket)

`$XDG_RUNTIME_DIR/psync/psync.sock` (directory `0700`, socket `0600`),
ConnectRPC over HTTP/1.1, package `psync.local.v1`. Its clients are the CLI
and the desktop app.

| Service | For |
| --- | --- |
| `DaemonService` | `GetInfo`: version, directories, schema, identity, protocol range |
| `PeerService` | probing, adding, accepting, forgetting and listing peers |
| `FolderService` | adding, joining and listing parent folders; opting out and in; pausing and resuming |
| `StatusService` | the full status, the cheap summary the tray follows as a stream, a project's change history, sync activity and the time to reconcile |
| `RuleService` | rules, approvals, their history and undo, pending large files |
| `ConflictService` | listing, showing and resolving file conflicts |
| `TrashService` | listing and restoring the trash |
| `AdminService` | granting and revoking admin, the audit log |

It keeps to unary and server-streaming RPCs, since bidirectional streaming
would need HTTP/2 without TLS on both ends. **The local API is mounted
twice**: on the socket, and on the peer listener as the admin mount, so
every local API service is remotely administrable by peers granted admin,
except the procedures marked local-only (see
[remote-admin.md](remote-admin.md)).

### Peer API (mutual TLS)

`:8486` on every interface, HTTP/2 over TLS 1.3, ConnectRPC, package
`psync.peer.v1`. Each machine presents a self-signed Ed25519 certificate
and is identified by the SHA-256 of its public key.

| Service | Protocol version | Who may call |
| --- | --- | --- |
| `PairingService.RequestPairing` | 1 | any certificate, rate limited |
| `PeerService.Hello` | 1 | approved peers |
| `SyncService.Sync` (file sync, one bidirectional stream per pair) | 2 | approved peers |
| `RuleSyncService` (`Follow`, `Ack`) | 2 | approved peers |
| `GitService` (`WatchRepos`, `GetRefs`, `FetchPack`) | 3 | approved peers |
| `/admin/<local API procedure>` | 4 | approved peers with an admin grant |

**Peers negotiate a protocol version**: each announces the range it speaks
(currently 1 to 4) and the pair uses the highest both speak. A subsystem
whose version is not reached is simply not started for that peer, and
`psync peer list` shows a peer whose range does not overlap as needing an
upgrade. Messages are capped at 4 MiB, and connections send HTTP/2
keepalive pings so a sleeping peer is noticed. The peer service's
connection loop contacts every approved peer once a minute to exchange
hellos and addresses; each sync engine dials its own streams.

### MCP (loopback)

`http://127.0.0.1:8485/mcp`, plain HTTP, the streamable HTTP transport in
stateless mode. Tools call the subsystems in-process, as the local API
services do; there are no peer or admin tools. The listener refuses to
bind a non-loopback address. See [mcp.md](mcp.md) for the tools and
[security.md](security.md#mcp) for the request checks.

## Packages

How the packages under `internal/` map onto the picture above.

- **Entry points**: `cmd/psync` (calls `internal/cli`) and `cmd/psync-app`.
- **Command line**: `cli`, the command tree.
- **Daemon lifecycle**: `daemon` opens, wires and serves everything;
  `config` locates an instance; `systemd` holds the unit and `sd_notify`;
  `logging` sets up slog and the journald handler; `version`.
- **Storage**: `db` (SQLite and migrations) and `index` (folders, projects
  and entries).
- **Trees**: `scanner`, the cheap scan; `watch` and `watch/watchtest`, the
  fsnotify watcher; `activity`, the states, watches, schedules, demotion
  and echo suppression; `pathsafe`, validating every path, and the
  case/normalisation fold key; `treefs`, symlink-free file operations with
  `renameat2` and `syncfs`.
- **Replication**: `filesync` for files ([file-sync.md](file-sync.md),
  [first-sync.md](first-sync.md)); `gitsync` for repositories
  ([git-sync.md](git-sync.md)); `rules` and `rulesync` for rules
  ([rules.md](rules.md)); `history`, the change history.
- **Peers**: `identity` (key, certificate, fingerprint); `peering` (the
  peer listener, pairing, the peer rows, the connection loop);
  `remoteadmin` (forwarding, the admin mount, grants, the audit log; see
  [remote-admin.md](remote-admin.md)).
- **Local API**: `localapi`, the service implementations and clients;
  `status`, what `psync status` gathers; `conflictview`, both versions of a
  conflict and their diff.
- **MCP**: `mcpserver`, the server, its tools and its HTTP checks
  ([mcp.md](mcp.md)).
- **Desktop app**: `app`, the app's logic without Fyne, and `appui`, the
  Fyne GUI ([desktop-app.md](desktop-app.md)).
- **Generated**: `gen`, protobuf and Connect code from `proto/`, never
  edited by hand.
- **Tests**: `daemontest`, running several daemons in one test process.

`filesync` imports `rules`, never the other way; the daemon joins the
engines to each other through callbacks on their options (a peer's change
marks a project active, git sync waits for file sync to place a commit's
files). [development.md](development.md) has the conventions for each
package.
