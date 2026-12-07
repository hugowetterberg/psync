# File sync

How psync replicates working-tree files between peers: what
`internal/filesync` does, in the order a change travels, why the apply
pipeline and the conflict rules are the way they are, and where the engine
stops short. [architecture.md](architecture.md) places it among the other
subsystems; [git-sync.md](git-sync.md) covers what happens inside `.git`.

## What an entry carries

The index has one entry per file, directory and symlink in a project, and
a tombstone for each one that went away. A file is its BLAKE3 hash, its
size and its exec bit; a symlink is its target text, synced as a link and
never followed; a directory is an entry of its own, so empty directories
sync. Of the mode bits only the exec bit travels, which is what git tracks
too; owner and group are never touched, and extended attributes are not
synced. Hard links are not preserved, since a rename into place breaks
them. mtime travels with full precision, because it decides conflicts.

## Versions

Every entry of the index has a **version vector**: for each peer that has
changed the entry, the counter of its latest change. Comparing two vectors
says whether one version succeeds the other, or whether they were made
concurrently.

- A peer's counter is its local sequence number at the time of the change.
  Sequence numbers come from the `index_seq` row, never from
  `max(entry.seq)`, start at the time in microseconds, and are moved up to
  the time again at every start. So a counter never starts over, also not
  after a tombstone was released, the state database was lost, or a backup
  was restored. A machine that lost its database and kept its identity
  makes versions that are concurrent with what the peers hold, which is a
  first sync, rather than versions that look older.
- The scanner knows nothing of versions. It bumps an entry's `seq` when the
  content changes; the engine **stamps** such entries before it announces
  or compares them: the stored version with this machine's counter set to
  the entry's `seq`. `entry_version.seq` records which `seq` a version
  belongs to, so an entry is unstamped exactly when the two differ.
- An entry with an intent row is neither stamped nor announced (see
  [Applying](#applying)).
- A scan compares the tree with the index as it read it when it started,
  so each of its writes is conditional on the entry still having the
  sequence number it compared with. A peer's change applied meanwhile
  is never overwritten with what the scan saw before it, which would give
  the applied content a new sequence number, and so a version of this
  machine's. The scan's dropped writes are left out of its result, and
  the scan is made again, up to three times, to look at those paths
  against the index as it now is.
- Versions are stored as JSON objects in `entry_version`, with the peer
  that made the version (`modified_by`), which breaks equal mtimes.

## The stream

Peers that speak peer protocol 2 keep one bidirectional stream per pair,
`psync.peer.v1.SyncService/Sync`, on the mutual-TLS peer listener. It is
mounted with `peering.Service.HandleApproved`, so only an approved
certificate can open it, and forgetting a peer ends its stream. Every
approved peer of a parent folder is trusted with all of it; there is no
narrower grant to check per call (see [security.md](security.md)).

The stream is symmetric: both sides send the same messages.

A parent folder takes part only once this machine has scanned it
completely: until then it is left out of the hello, and when the scan is
done, the streams whose hello left it out are reopened (see
[the first scan](first-sync.md#the-first-scan)). A peer that sends an
update for a folder the hello left out is answered by closing the stream.

- Either side may dial. When both do, the stream dialed by the smaller
  peer ID is kept. Peers without a stream are dialed every dial interval
  (15 s); when a stream that was open ends, the side that dialed it dials
  again at once, at most once per dial interval, so that a stream closed
  to be reopened with a new hello, as at the end of a first scan, is not
  down until the next interval.
- `SyncHello` carries the sender's index ID and, per project, the last
  sequence number of the receiver's index it has made durable. The sender
  resumes after it if the index ID is still its own, and from the start
  otherwise. It also takes that number as all the receiver is known to
  hold: an applied acknowledgement beyond it, from before the stream
  ended, may have been undone by a power loss before the receiver's
  commit. The hello also says which projects the sender opted out of,
  and which parent folders it is still scanning for the first time.
- `IndexUpdate` announces up to 1000 entries of one project, in sequence
  order. Nothing is announced from a parent folder without its `.psync`
  directory, as on an unmounted disk or a deleted folder: its files could
  not be served, and every path in it would look deleted. Its changes
  wait until the folder is back. A scan writes the tombstones of what it
  finds gone children first, so a directory's deletion is announced after
  the deletion of everything in it. A live file over the large-file limit that no approval matches
  is left out; an approval gives it a new sequence number, which sends it
  (see [large files](rules.md#large-files)). At most four may be
  unacknowledged, so a receiver never queues a whole index. It also says
  when the sender's project directory is gone (see
  [Deleting a project](#deleting-a-project)).
- `GetFiles` asks for whole files, `GetChunkList` and `GetRanges` for the
  chunks of a large one; `FileBatch` carries the pieces, many small files
  to a message.
- `Progress` reports the receiver's two watermarks in the sender's index
  of a project: **applied** (renamed into place) and **durable** (flushed
  and committed). The in-sync check over MCP goes by applied, so an agent
  does not wait for a peer's disk flush; releasing tombstones goes by
  durable, so a peer that acknowledged a deletion and then lost power
  cannot bring the file back.

Messages are capped at 4 MiB (`peering.MaxMessageBytes`); a piece of file
data is at most 1 MiB. The connection sends HTTP/2 keepalive pings.

## Transfer

Content is identified by its BLAKE3 hash.

- A file under 16 MiB is sent whole. The sender reads it, hashes it,
  stats it again, and only then sends it; if the hash is not the one asked
  for, it answers *unavailable* and has the scanner look at the directory,
  so that the entry for what is there now follows. The receiver hashes
  what arrives before it goes anywhere near the tree.
- A larger file is cut into chunks with FastCDC (256 KiB to 4 MiB, 1 MiB
  on average). The receiver asks for the chunk list, takes the chunks it
  already has, and asks for the rest:
  - chunks in the temporary file of an interrupted transfer, which is
    named `partial-<content hash>` and kept for at least seven days;
  - chunks of the old local version of the same path, found by cutting
    that file the same way.
  Every chunk is verified against the list, and the whole file against
  its hash, before it is applied.
- The chunk index is the `file_chunk` table, keyed by content hash. A
  sender answers from it without reading the file when the file's stat is
  the one the index recorded the hash with.

Content is looked for at the same path only: a renamed file is
transferred again.

## Applying

One `IndexUpdate` is applied as a unit, under a lock per project, in this
order:

1. Every entry is compared with the local one and classified (below).
2. Content is fetched and written, verified, to `<parent>/.psync/tmp`.
3. An intent row per path the batch changes is committed, in a transaction
   that is synced to disk (`synchronous=FULL` for that commit; the
   database otherwise runs with `NORMAL`).
4. Each path is put in place: `renameat2(RENAME_EXCHANGE)` when something
   is there, so that the path is never missing, `RENAME_NOREPLACE` when
   nothing is. Deletions go first, children before parents; the rest
   follows, parents before children.
5. What a swap displaced is hashed. If it is what the index has, it is an
   old version and goes to the trash. If it is not, a local edit the
   scanner had not seen has been caught intact, and it is kept as a
   conflict loser.
6. The applied watermark is sent.
7. The filesystem is flushed, once for the batch. Flushes of several
   batches that wait at the same time are merged into one.
8. In one transaction: the index rows, their versions, the trash and
   conflict records, and the received watermark are written, and the
   intent rows removed.
9. The durable watermark is sent.

**The index row is committed only after the flush that covers the file**,
and only for a path that had an intent row before it was touched. The order
exists because of power loss: an index row committed before its flush
would, after a power cut, make an old or zero-length file look like a new
local change, and that change would win on every peer. With the intent
row, a mismatch found after a crash is "fetch again", never a local edit
(see [After a crash](#after-a-crash)).

Flushing is `syncfs(2)` once per batch rather than an `fsync` per file.
`syncfs` flushes the whole filesystem, other programs' dirty data
included, but per-file flushing is what limits syncing many small files.

The watcher is told about step 4 before each rename and again after it,
so that the events of psync's own writes are not taken for the user's.
Once a batch has changed the tree, the project becomes active, as any
change from a peer makes it (see
[watching and activity states](running.md#watching-and-activity-states)).

Durability is the `filesync.Durability` interface. `Syncfs` is the only
implementation, and the swap needs Linux's `renameat2`; on other systems
`internal/treefs` returns `errors.ErrUnsupported`, and psync does not
build there at all (see the [README](../README.md#limitations)).

All tree I/O of an apply goes through `internal/treefs`: directories are
opened one component at a time with `O_NOFOLLOW`, and every operation
names one entry of an open directory. A symlink is never followed,
whether it points out of the tree or not.

### Classifying an entry

- Not for file sync: the part of a repository that is not synced as
  files (see [Repositories](#repositories)), a path `pathsafe` refuses, a
  path the local rules ignore. Skipped.
- The remote version is equal to or older than the local one: skipped.
- Newer, same content: the local entry takes the version; nothing on
  disk changes.
- Newer, other content: applied.
- Concurrent, same content: both machines merge the two versions. This is
  what makes identical trees sync without a transfer (see
  [first-sync.md](first-sync.md)).
- Concurrent, other content: a conflict (see [Conflicts](#conflicts)).

A directory that is about to be replaced by a file, or deleted, is only
removed if the peer has seen everything in it: every tracked entry below
it has a sequence number the peer had acknowledged when it sent the
update, or the update itself carries a version of the entry that has
seen this machine's, and nothing on disk below it is both untracked and
not ignored. The second covers content this machine got from the peer
and announced back, deleted before the peer's acknowledgement of that
announcement arrived.
Then it moves to the trash as a unit, ignored content included.
Otherwise the directory stays, with a new version of this machine's, and
the scanner is asked to look.

A parent directory that has to be created for a peer's file, and that the
index does not have as a live directory, gets an intent row and a version
of this machine's like any other change.

### After a crash

`Engine.Recover` runs when the daemon opens, before anything is scanned or
synced. For every intent row it looks at the path:

- It holds the intended version: the apply got as far as the rename. The
  filesystem is flushed and the index row committed.
- It holds what the index has: the rename did not happen, or did not
  survive. The intent is dropped. The received watermark was not advanced,
  so the peer sends the entry again.
- It holds something else: a power loss kept the rename and lost the
  data. The intent stays, in state `refetch`. Until a version at least as
  new as the intended one has been applied, the path is not stamped and
  not announced, whatever the scanner makes of it; what is displaced then
  goes to the trash (`recovered`), not to the conflicts.

A displaced file whose trash or conflict record was lost with the crash is
found again by its name, which is the intent's temporary name without the
suffix. Temporary directories are emptied, `partial-*` files excepted.

### Repositories

A `.git` directory is mostly [git sync](git-sync.md)'s. File sync carries
what is plain configuration, and the directory itself:

- `.git/config`, `.git/description`, and everything under `.git/hooks`
  and `.git/info` are synced like any other file. Lock files (`*.lock`)
  are not.
- The `.git` directory is an entry, so that it is created where a
  repository appears and deleted where one is deleted. A `.git` *file*
  (a linked worktree, a submodule) is not synced.
- Everything else in it is neither announced nor served nor applied:
  objects, refs, `HEAD`, the index, reflogs, and the state of an
  operation in progress.

When a peer deletes a `.git` directory, the local one moves to the trash
with one rename (reason `deleted-git`), whatever is in it: nothing in it
is replicated as files, so there is nothing the peer could be said not to
have seen. The tombstones of its config and hooks then find nothing left.
A sender whose update holds such tombstones puts the directory's own
tombstone at the front of that update, so that the repository goes whole
even when the two would fall into different updates.

### Deleting a project

A project that is deleted as a whole on one machine (its directory is
gone, in a parent folder that is there) is announced with `project_gone`
on its `IndexUpdate`s. The
receiver moves its own project directory to the trash with one rename
(reason `project-deleted`, ignored content and repository included)
before it applies the update, provided nothing in it is news to the
sender: every tracked entry has been acknowledged by the sender, and
nothing on disk is both untracked and not ignored. Otherwise the project
stays, the sender's deletions are applied file by file as usual, and what
the sender had not seen travels back to it.

The project's rows stay in the index on both machines, as tombstones
until they are released.

## Tombstones

A deletion is an entry with `deleted = 1`. It is dropped once every peer
that holds the project has reported a durable watermark at or beyond it.
The peers that hold a project are the rows of `peer_project`: a peer gets
one when a stream with it first covers the project, and loses it when it
opts out or is forgotten (the rows go with the `peer` row). With no such
peer, tombstones are dropped at once.

A peer that applied a deletion and lost power before its flush has not
reported it durable, so the tombstone is still there to delete the file
again after its restart.

## Conflicts

Two concurrent versions with different content are decided the same way
on both machines: an edit beats a delete, a directory beats a file or
symlink, then the newer mtime wins (full nanosecond precision), then the
higher peer ID of the two machines that made the versions. **Every machine
computes the same winner from the two versions alone**, so they converge
without a further round. Because an edit beats a delete, a file you meant
to delete can come back once, when another machine edited it
concurrently.

Losers are kept in `<parent>/.psync/conflicts`, not next to the file, so
working trees and `git status` stay clean until you decide.

- The machine holding the loser applies the winner, with the merged
  version, and keeps the loser in `<parent>/.psync/conflicts/<id>`. The
  machine holding the winner does nothing; the merged version reaches it
  as an ordinary successor. Merging on both sides would hide the conflict
  from the loser's machine.
- A delete that lost has nothing to keep. It is recorded as a resolved
  conflict, on the machine that deleted, on the one whose edit won, or on
  both, depending on which sees the other's version first.
- A local edit caught by a swap (step 5 above) is a conflict of its own
  kind, `local-edit`: the peer's version is in place whatever the mtimes
  say.

`Engine.Conflicts` lists them, `ConflictLoser` opens a kept loser, and
`ResolveConflict` resolves one: keep the current version (the loser moves
to the trash), restore the loser in place (the current version moves to
the trash), or write the loser next to the file as
`<name>.conflict-<time>-<peer><ext>`.

## Trash

`<parent>/.psync/trash/<id>` holds what a peer's change displaced:
overwritten files, deleted files, directories deleted with their ignored
content, a repository or a whole project a peer deleted, a project this
machine opted out of, and what recovery found. The trash is what makes an
agent's `rm -rf`, replayed on every machine, recoverable.

A repository's `config`, `hooks` and `info` are files like any other here,
and go to the trash when a peer overwrites or deletes them; objects and
refs never do, since they are not replicated as files (see
[git-sync.md](git-sync.md)).

Each item has a row in `trash`. `Engine.Trash` lists them, `RestoreTrash` moves
one back where it was (failing if something is there), and the engine
purges items older than 30 days once an hour, along with files in the
trash directory that no row accounts for.

## Opting out

`Engine.OptOut` moves the project directory into the trash with one
rename, removes its index rows without leaving tombstones, and records
the opt-out. Streams are reopened so that the hello tells the peers, which
then send nothing for the project and stop waiting for this machine's
acknowledgements. `Engine.OptIn` moves the directory back if the trash
still has it, scans it, and lets the ordinary rules merge it: identical
files are in sync, files that differ are conflicts, and files deleted
elsewhere in the meantime come back.

## Pausing

`Engine.Pause` stops syncing a project on this machine without touching its
copy, and records the pause in `project_pause`. The scanner and the activity
manager carry on, so the index stays current and local changes are stamped
with versions as usual. Streams are reopened, and the hello marks the project
`paused`:

- Neither side announces the project to the other, and the paused machine
  serves none of its content.
- The peers keep their `peer_project` row, unlike after an opt-out: the
  paused machine still holds its copy, so tombstones wait for it, and the
  first stream after the resume picks up from the watermarks.
- A batch that reaches a paused project anyway, from a peer that predates
  pausing, is dropped and not acknowledged, so it is sent again after the
  resume.

`Engine.Resume` clears the pause and reopens the streams. What changed on
either side meanwhile is exchanged by the ordinary rules: changes made on
one side arrive, deletions are applied, and a file edited on both sides is a
conflict.

Pausing an opted-out project fails with `ErrOptedOut`. Git sync leaves the
repositories of a paused project alone too (see
[git-sync.md](git-sync.md#what-is-not-supported)).

## Current limitations

- A project whose files were all deleted while its directory stayed
  leaves an empty directory on the peers, as it does on the machine that
  emptied it. So does a deleted project that never had an entry.
- Until a rule change has reached a machine, the two can disagree about
  what is ignored. An entry a machine ignores is acknowledged without
  being stored.
- Opting out and in, and pausing and resuming, have commands (see
  [status.md](status.md)). Pausing has no MCP tool. Conflicts
  are listed and resolved over MCP (see [mcp.md](mcp.md)), through the
  local API's `ConflictService` and with `psync conflict` (see
  [remote-admin.md](remote-admin.md)), and in the desktop app. The trash
  is reachable over MCP, through the local API's `TrashService` and in
  the desktop app (see [desktop-app.md](desktop-app.md)), but has no
  command. Restoring from the trash and resolving a conflict write into the tree
  without telling the watcher, so those writes count as the user's
  activity.
- The power-loss tests simulate the loss by damaging files between a
  failpoint and a restart. Nothing drops a real page cache.
