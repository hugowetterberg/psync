# First sync

What happens when psync pairs a parent folder that already exists on more
than one machine, such as a `~/Projects` that Syncthing has kept identical,
and how to move such a folder from Syncthing to psync. The same applies
whenever a machine's index of a folder starts empty: after the state
database was lost, and when a forgotten peer is paired again.

## Moving a folder from Syncthing

1. In Syncthing, remove the folder on every machine, or stop Syncthing.
2. Delete the `.stfolder` marker at the root of the folder on every
   machine. Syncthing refuses to sync a folder whose marker is gone, so
   this is also what keeps a Syncthing that is still running from coming
   back to it.
3. On one machine, `psync folder add ~/Projects`; on the others, the
   `psync folder join <id> ~/Projects` that it prints.

`psync folder add` and `join` refuse a directory while a `.stfolder`
marker shows that Syncthing still manages it: at the folder's root, at the
root of one of its projects (a folder Syncthing synced per project), or at
the root of a directory above it. Two sync engines on one tree would undo
each other's changes. The error names every marker it found.

Syncthing's leftovers are ignored by the built-in defaults, so they are
neither synced nor removed: `.stignore`, `.stfolder` and `.stversions`
anywhere below a project, `*.sync-conflict-*` files, and the temporary
files `.syncthing.*.tmp` and `~syncthing~*.tmp`. At the root of a parent
folder, `.stfolder` and `.stversions` are never projects. Delete them
when you no longer want them.

## The first scan

A newly registered folder is scanned completely before it takes part in
sync. Every file is new to the index, so every file is hashed. The scan
has no rate limit (the scanner's usual 64 MiB/s and 20,000 entries/s do
not apply), since nothing of the folder syncs until it is done and the
throttle would only make the wait longer. It still runs in the idle I/O
class, which is what keeps an unthrottled scan from making the machine
sluggish on a disk whose scheduler honours the class (BFQ, mq-deadline);
on an otherwise quiet disk the class costs nothing, and under "none" it
has no effect. On a large tree the scan still takes a while. The daemon logs it at info level, with
the attributes as journal fields:

- when the scan starts, and when it is done (`hashed_bytes`, `duration`);
- `first scan of a project done` for every project, with `project`,
  `files` (hashed), `entries` (visited), `hashed_bytes` and `duration`;
- `first scan of a parent folder in progress` every 30 seconds
  (`filesync.Options.FirstScanProgress`), with `projects_done`,
  `projects`, `hashed_bytes`, `rate` and `duration`.

So `journalctl --user -u psync FOLDER_ID=<id>` shows where a slow first
scan spends its time: a rate well below what the disk can read points at
I/O contention, which the idle I/O class yields to. Until the scan is
done:

- the folder is left out of this machine's hello on every sync stream, so
  no peer sends anything for it;
- this machine announces nothing for it.

The hello names the folder as one in its first scan instead
(`SyncHello.first_scan_folders`), so that the peer can tell the scan from
a folder this machine does not have.

When the scan is done, the streams whose hello left the folder out are
reopened, and the folder is synced from then on. The scan is retried at
every dial interval if it fails, for example while the folder is not
mounted. That the first scan is done is recorded in the database
(`folder_first_scan`), so a restart does not repeat the wait.

### How a first scan is reported

While either side's first scan of a folder runs, nothing reports the two
as in sync for its projects, whatever the watermarks say:

- `psync status` shows the peer as `first scan` (`ProjectPeer.state` is
  `PROJECT_PEER_STATE_FIRST_SCAN`, `in_sync` false), and, on the machine
  that scans, the folder as `first scan running`;
- the tray's summary is syncing;
- the MCP in-sync check reports the peer as `first-scan` and `in_sync`
  false, and on the machine that scans sets `first_scan`. Its wait keeps
  going until the peer is really in sync, through the reopened streams
  that end a first scan (see [mcp.md](mcp.md#the-in-sync-check)).

A peer that predates `first_scan_folders` does not send it. Its first scan
looks like a folder it does not have: `opted out` in `psync status`,
`not-sharing` to the in-sync check. The field is additive and needs no new
protocol version.

The wait is what makes the merge below possible: an entry of a peer's that
arrived before the local file was indexed would look like a new file, be
fetched, and be swapped over the local one, which would then be kept as a
caught local edit whether or not it was identical.

## Merging by hash

Neither machine has a version of the other's yet, so every pair of entries
for the same path is concurrent, and is decided by content:

- **Identical content** (the same BLAKE3 hash and exec bit, the same
  symlink target, or both a directory) is in sync. Both machines merge the
  two versions, and nothing is transferred or written. The mtimes may
  differ; each machine keeps its own.
- **Different content** is an ordinary conflict, decided as any other: an
  edit beats a delete, a directory beats a file, then the newer mtime
  wins, then the higher peer ID. The losing version is kept in
  `<parent>/.psync/conflicts` (see
  [conflicts](file-sync.md#conflicts)).
- **A path on one machine only** is a create on the other.

So the transfer is exactly the files that differ and the files one side
lacks. Git repositories merge the same way: identical objects are found on
both sides by git sync's negotiation and are not sent, identical refs
converge, and a branch one machine has alone travels as a pack (see
[git-sync.md](git-sync.md)).

### Resurrection

There is no shared history to say that a file was deleted. A file deleted
on one machine while Syncthing was stopped, and still present on another,
comes back on the machine that deleted it. The same happens after losing
the state database, and when a forgotten peer is paired again. Delete such
files again once the first sync is done.

## Testing it

`TestFirstSyncMergesByHash` in `internal/filesync` builds two trees as
Syncthing would have left them, with differences of every kind, and checks
what is transferred, what becomes a conflict, and that Syncthing's
leftovers stay put. Its second machine scans slowly, so that the peer's
index arrives long before its first scan is done.

`TestFirstScanIsNotInSync` in `internal/mcpserver` and
`TestStatusShowsFirstScan` in `internal/cli` hold a first scan open with
`filesync.Options.BeforeFirstScan`, and check what the status, the sync
summary and the in-sync check report on both machines while it runs and
after.

`TestFirstScanIsNotThrottled` and `TestFirstScanIsNotThrottledByEntries`
in `internal/scanner` check that a first scan ignores the scanner's rate
limits and a later scan does not; `TestFirstScanLogsProgress` in
`internal/filesync` checks the progress lines.

`PSYNC_TEST_FIRST_SYNC_TREE=<dir> go test ./internal/filesync -run
TestFirstSyncRealTree` does the same with two copies of a real parent
folder (see [development.md](development.md#checks)).
