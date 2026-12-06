# File sync

How psync replicates working-tree files between peers: what
`internal/filesync` does, in the order a change travels. The reasons behind
the design are in the design document; this describes the software as it
is, including where it stops short.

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
- Versions are stored as JSON objects in `entry_version`, with the peer
  that made the version (`modified_by`), which breaks equal mtimes.

## The stream

Peers that speak peer protocol 2 keep one bidirectional stream per pair,
`psync.peer.v1.SyncService/Sync`, on the mutual-TLS peer listener. It is
mounted with `peering.Service.HandleApproved`, so only an approved
certificate can open it, and forgetting a peer ends its stream. Every
approved peer of a parent folder is trusted with all of it, as the design
says; there is no narrower grant to check per call.

The stream is symmetric: both sides send the same messages.

A parent folder takes part only once this machine has scanned it
completely: until then it is left out of the hello, and when the scan is
done, the streams whose hello left it out are reopened (see
[the first scan](first-sync.md#the-first-scan)). A peer that sends an
update for a folder the hello left out is answered by closing the stream.

- Either side may dial. When both do, the stream dialed by the smaller
  peer ID is kept.
- `SyncHello` carries the sender's index ID and, per project, the last
  sequence number of the receiver's index it has made durable. The sender
  resumes after it if the index ID is still its own, and from the start
  otherwise. The hello also says which projects the sender opted out of.
- `IndexUpdate` announces up to 1000 entries of one project, in sequence
  order. A live file over the large-file limit that no approval matches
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
  and committed).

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
3. An intent row per path that will change is committed, in a transaction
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

The watcher is told about step 4 before each rename and again after it,
so that the events of psync's own writes are not taken for the user's.
Once a batch has changed the tree, the project becomes active, as any
change from a peer makes it (see
[watching and activity states](running.md#watching-and-activity-states)).

Durability is the `filesync.Durability` interface. `Syncfs` is the Linux
implementation; macOS needs its own, as it does for the swap
(`internal/treefs` returns `errors.ErrUnsupported` there).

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
update, and nothing on disk below it is both untracked and not ignored.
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
gone) is announced with `project_gone` on its `IndexUpdate`s. The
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
higher peer ID of the two machines that made the versions.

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
machine opted out of, and what recovery found.
Each has a row in `trash`. `Engine.Trash` lists them, `RestoreTrash` moves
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

## What is not there yet

- A project whose files were all deleted while its directory stayed
  leaves an empty directory on the peers, as it does on the machine that
  emptied it. So does a deleted project that never had an entry.
- Until a rule change has reached a machine, the two can disagree about
  what is ignored. An entry a machine ignores is acknowledged without
  being stored.
- Opting out and in have commands (see [status.md](status.md)). Conflicts
  are listed and resolved over MCP (see [mcp.md](mcp.md)), through the
  local API's `ConflictService` and with `psync conflict` (see
  [remote-admin.md](remote-admin.md)), and in the desktop app. The trash
  is reachable over MCP, through the local API's `TrashService` and in
  the desktop app (see [desktop-app.md](desktop-app.md)), but has no
  command yet. Restoring from the trash and resolving a conflict write into the tree
  without telling the watcher, so those writes count as the user's
  activity.
- The power-loss tests simulate the loss by damaging files between a
  failpoint and a restart. Nothing drops a real page cache.
