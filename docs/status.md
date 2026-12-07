# Status, history and folders

What `psync status`, `psync history` and the folder and project commands do,
and where in the code. All of them are clients of the local API, so they
need a running daemon; point them at an instance with `--socket`.

## `psync status`

`StatusService.GetStatus` (`internal/status`, wrapped by
`internal/localapi/status_service.go`) reports:

- **Peers**: every known peer with its pairing state and whether a sync
  stream is open.
- **Folders**, each with its projects: the activity state (active,
  inactive, dormant, opted out, paused, or unknown before the activity
  manager has picked the project up), when it entered the state, when it is next scanned
  (resting projects), the paired peers with how each is doing with the
  project, and the number of open conflicts. A folder without a `.psync`
  directory is shown as not available; nothing is scanned or synced there.
  A folder whose first scan on this machine is still running says so
  (`first_scan`); it takes no part in sync until the scan is done.
- **A peer's state with a project** (`ProjectPeer.state`, shown in
  brackets after the peer): `offline`; `opted out`, when the peer is
  connected but does not take part in the project (it opted out, or lacks
  the parent folder); `first scan`, while the first scan of the parent
  folder runs on this machine or on the peer; `syncing`, when it is behind;
  `in sync`, when it has every local version in place; `paused`, when the
  peer is connected but paused the project. A project this machine paused
  lists no peers, since nothing is exchanged with them. During a first scan
  the peer is never in sync, since nothing of the folder syncs until both
  sides are done (see [first-sync.md](first-sync.md#the-first-scan)). The
  booleans `connected`, `shares` and `in_sync` remain, and cannot tell a
  first scan from syncing; a client should show `state`.
- **Demoted directories** under their project, with the reason: a demotion
  rule (and which), too many data files, or the watch limit. Demotions are
  worked out when a project is active, so a resting project lists none.
- **Conflicts**: the unresolved ones, with the peers that made the losing
  and the winning version.
- **Stale locks**: regular files named `*.lock` in a project's `.git`
  directory (the object store and `modules` are not searched) older than
  `status.DefaultStaleLockAge`, ten minutes. They are only reported, never
  removed. Tests tune the age with `daemontest.WithStatus`.

`StatusService.GetSyncSummary` sums this up for the desktop app's tray:
it is syncing while a connected peer is behind with a project it shares,
a first scan on either side included, or while a first scan of a parent
folder runs on this machine (`first_scan_folders`).

`StatusService.WatchSyncSummary` streams the summary instead: it sends it
at once and again whenever it changes, and the tray follows it rather
than polling. The daemon works the summary out again only when something
it is made from may have changed, as `filesync.Engine.Changed`,
`rules.Store.Changed` and `peering.Store.Changed` report: the index or a
peer's progress, a rule, a peer row. It waits 150 ms for the rest of a
burst, works it out at most every 500 ms, and at least every 30 s for what
no signal covers, such as a disk going away. So an idle tray costs
nothing, and a change shows within about half a second. A daemon that
stops ends the streams first, since `http.Server.Shutdown` would otherwise
wait for them. A tray talking to a daemon too old to stream polls
`GetSyncSummary` every two seconds.

Neither call may cost per project: the collector reads the sync state of a
folder's projects in a fixed number of queries
(`filesync.Engine.FolderSyncStatus`), however many projects there are.
Unlike `Engine.SyncStatus`, which `WaitInSync` uses, it only reads: it
neither stamps local changes nor wakes the sync streams, which the engine
does by itself within its poll interval. On a folder of 150 projects and
100,000 files a summary costs the daemon a few milliseconds
(`BenchmarkStatusLargeFolder`).

The search for stale locks is what makes `GetStatus` expensive on a real
machine: it walks the `.git` directory of every project, some 75 ms for
170 repositories. `skip_stale_locks` leaves it out; the desktop app sets
it everywhere but its Diagnostics tab.

## Sync activity

File sync notes every file it moves, in either direction, with the bytes
that crossed the wire: for a large file of which a few chunks changed,
those chunks, not the file's size. The notes are added up in memory per
file, way and peer, and written to `sync_transfer` every two seconds in
one transaction; the engine's hourly chores drop rows older than two
days (`filesync.TransferRetention`). `StatusService.GetSyncActivity` sums
them per project in five-minute or hourly intervals on the clock, the
last one the current one, for a parent folder, a project or everything,
received, sent or both; `WatchSyncActivity` sends that again whenever
more is written or the window moves on, at most once a second, and
`ListTransfers` lists the files of a span, the most bytes first. Both
read `sync_transfer` by its time index.

The **time to reconcile** rides along: how long a change took to be in
place on the other machine, both ways. When this machine sends an
`IndexUpdate`, it notes the entries in it that it made itself
(`entry_version.modified_by` is this machine; what it applied from a
peer and announced on is that peer's to time). Only entries actually
sent count: an update's range also covers what it leaves out, such as
the inside of a repository. When the peer acknowledges the update, those
changes are timed from their index time, when psync noticed them, to the
acknowledgement: one sample per acknowledgement and project, with the
number of changes and their mean, kept as outgoing.
The machine then sends the peer a `ReconcileReport` on the sync stream
with the same figures, and the peer keeps them as incoming. Both ends of
every sample are on the clock of the machine that made the change, so
the machines' clocks need not agree; a report dated in the receiver's
future is dated now. A peer that does not know the message ignores it.
A range of more than 2,000 changes, as after a first scan, is left out,
and so is a change that waited more than an hour for a peer that was
away.

Samples are written to `reconcile_sample` with the transfers and pruned
with them, so a restart keeps the hour. The response carries, for the
direction asked for, their mean over the last minute and per minute over
the hour, weighted by the changes each stands for. The stream looks
again at every minute, which moves both on, and whenever more is
written, at most once a second.

## `psync history <folder> <project> [path]`

`StatusService.ListHistory` lists, newest first, what was applied to a
project from peers: create, modify or delete of a path, the peer that made
the change (`changed_by`) and the peer that sent it (`received_from`), which
differ when it travelled through a third machine. `<folder>` is a folder ID
or the folder's path; paths are relative to the project root, and a path
also lists what is below it.

The history lives in `change_history` (`internal/history`) and is written in
the transaction that commits an apply (`applier.commit`), so it is exactly
what the index says happened. It is pruned after `history.Retention`, 90
days, by the engine's hourly chores.

What is not in it: changes made by the user on this machine, since the
machine that made a change is the one that knows it did, and directories
created only to hold something else. A deleted file's history on a peer
therefore says which peer deleted it; on the machine that deleted it, there
is nothing to look up.

## Folders and projects

- `psync folder add <path>` makes an existing directory a parent folder
  with a new shared ID and prints the command to run elsewhere.
- `psync folder join <id> <path>` makes a directory (created if missing)
  this machine's copy of an existing folder.
- `psync folder list` lists them.
- `psync project opt-out|opt-in <folder> <project>` calls the sync engine's
  `OptOut` and `OptIn`; see [file-sync.md](file-sync.md#opting-out).
- `psync project pause|resume <folder> <project>` calls `Pause` and
  `Resume`; see [file-sync.md](file-sync.md#pausing).

Registering a folder refuses a path that overlaps an existing folder, an ID
that is registered at another path, and a directory that Syncthing still
manages (see [first-sync.md](first-sync.md#moving-a-folder-from-syncthing)).
It prepares the folder's `.psync` directory, starts watching it, and has
the sync engine scan it at once; the folder takes part in sync when that
first scan is done (see [first-sync.md](first-sync.md#the-first-scan)).
