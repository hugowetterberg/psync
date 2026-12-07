# Git sync

How psync replicates git repositories between peers: what
`internal/gitsync` does, why `.git` is split the way it is, what it leaves
to [file sync](file-sync.md), and where it stops short.

A repository's `.git` directory is not synced as plain files. It is split
into parts, each handled its own way:

| Part | Handling |
| --- | --- |
| objects and packs | fetched as packs built by git; each machine runs its own gc |
| refs, loose and packed, and `HEAD` | merged three ways, written through git's locks |
| `refs/stash` and its reflog | the reflog is merged entry by entry |
| the index | local; rebuilt from `HEAD` when the checked-out branch moves |
| reflogs of `HEAD` and of branches | local |
| `config`, `description`, `hooks/`, `info/` | synced as files, by [file sync](file-sync.md) |
| the `.git` directory itself | an entry of file sync: created and deleted with the repository |
| everything else | local |

### Why it is split

Each part is handled the way that keeps both machines' repositories valid
whatever either one does locally:

- **Objects are never synced as files.** Each machine runs its own gc, and
  nothing gc does is replicated, so gc can never delete an object the other
  machine still needs, and a full repack on one machine sends nothing.
- **Refs are merged as values, not files.** After `git pack-refs` (which gc
  runs), refs live as lines in one `packed-refs` file. Replicated as a file,
  `packed-refs` would drop every ref the losing side changed, and a deleted
  loose ref would bring back a stale packed value. Merging values and
  writing them through `git update-ref` works whatever the storage on
  either side.
- **The index stays local.** It embeds stat data that is only valid on the
  machine that wrote it. A synced index would be rewritten by the next
  `git status` on the receiver and synced back, over and over.
- **`HEAD` and branch reflogs stay local**, because they record that
  machine's checkouts and resets. The stash's reflog is the exception: it
  *is* the list of stashes, so it is merged, and `git stash list` shows the
  stashes of every machine.
- **Configuration, hooks and `info/` travel as files.** That is also what
  lets an approved peer run code as you (see [security.md](security.md)).

The daemon runs `git` as a subprocess (`psync daemon --git`, `PSYNC_GIT`;
`git` on `PATH` by default). Without the binary the daemon still runs and
syncs files, and logs that git-aware sync is off.

## Which repositories

A repository is a `.git` *directory* the index has as a live entry, at the
root of a project or anywhere below it. So a repository in an ignored
directory is not synced, and neither is a `.git` *file*, as a linked
worktree or a submodule has: it names a directory outside the tree.

Change detection rides on the index. The engine looks at the index when
its sequence number moves (`Options.PollInterval`, or `Engine.Notify`), and
reads a repository's refs again when the index has seen something change
that can change them: `HEAD`, `packed-refs`, anything under `refs/`, the
stash reflog, or the `.git` directory itself. A change to the index file,
to objects or to the other reflogs leads to nothing, which is why a
`git status` or a gc on one machine causes no traffic. Known repositories
are also compared by the live index entries of their refs, because the
tombstone of a deleted loose ref can be released before the engine looks.
Every repository is read again every ten minutes regardless.

So a repository's changes are noticed as fast as its project's files are:
at once in an active project, at the next scan in a resting one.

## The protocol

Peers that speak peer protocol 3 use `psync.peer.v1.GitService`, on the
mutual-TLS peer listener, behind the approval check. It is pull-based:

- `WatchRepos` is a stream each peer keeps open to every other. It
  carries the complete list of the sender's repositories in the parent
  folders both have, each with a digest of its refs and stashes, and is
  sent again whenever one changes.
- `GetRefs` returns one repository's refs, `HEAD` included, the lines of
  its stash reflog, its object format, and the sequence number of the
  sender's index of the project.
- `FetchPack` takes the object IDs the caller wants and a list of commits
  it has, and streams a pack.

When a peer's digest of a repository differs from the one last merged, the
receiver runs a round, described below. A round that fails is tried again
every `Options.RetryInterval` (30 seconds).

Only repositories found by this machine's own scan are served, and the
`.git` path a peer names must pass `pathsafe`, end in `.git`, and reach its
directory without crossing a symlink.

## A round

1. **Refs are read** from the peer and from the local repository
   (`git for-each-ref`, and `HEAD`), whatever their storage. Names and
   values from the peer are validated before they go anywhere near git's
   standard input.
2. **Objects are fetched.** The receiver wants every object a peer's ref
   or stash points to that it does not have. It sends those with its
   *haves*: the tips of all its refs, its sixteen newest commits, and
   older ones at doubling distances, so that histories that have diverged
   still find a common commit. The sender drops the haves it does not
   know and runs `git pack-objects --revs --thin`; the receiver pipes the
   result into `git index-pack --stdin --fix-thin --keep`. The `.keep`
   file protects the pack from a gc running at that moment, and is removed
   when the round ends. Then `git rev-list --objects` checks that
   everything the new refs reach is there; if not, everything is asked
   for once more.
3. **Refs are merged** three ways, per ref (see below).
4. **If the merge moves what `HEAD` stands for**, the round waits until
   file sync has applied the peer's index of the project up to the
   sequence number that came with the refs (`Options.WorktreeTimeout`, 20
   seconds per attempt; then the round is put off and tried again). The
   files are in place before the ref moves, so that a `git commit -a` in
   between cannot commit a revert.
5. **Refs are written** with `git update-ref --stdin`, in one transaction,
   each update guarded by the value the ref had when it was read. git
   takes its own locks, and the result is the same for loose and packed
   refs. Symbolic refs, `HEAD` among them, are written one at a time after
   that. Hooks do not run: psync's update is replication, not a push.
6. **The stash is merged** (see below).
7. **The index is rebuilt** if `HEAD` moved: `git read-tree HEAD`, then
   `git update-index --refresh`. Changes that were staged on the receiver
   are discarded from the index; the files stay. A row in
   `git_index_pending` is written before the ref moves and removed after
   the rebuild, so a rebuild that fails (the index is locked) or is cut
   short by a crash is done later.
8. **The base is stored**: what both machines now agree on.

A repository that exists on the peer and not here is not created by git
sync. File sync creates the `.git` directory, as it creates any directory;
git sync then makes it a repository (`HEAD`, `objects`, `refs`) without
running `git init`, which would write a config file of its own, and fills
it. In the same way a `.git` directory that was deleted here is not
brought back by a peer that still has it: its tombstone decides.

A repository counts as gone only when its `.git` directory is missing
from a parent folder that is there, with its `.psync` directory. On an
unmounted disk or a deleted parent folder it is unavailable instead:
what is known of it, its base included, stands until the folder is back.

## Merging refs

For every ref, and for every peer, the database keeps the value the two
machines last agreed on (`git_ref_base`). With it a ref the peer moved can
be told from one this machine moved:

- only the peer changed it: take the peer's value, also when that is a
  rewind, a rebase or a deletion;
- only this machine changed it: keep it; the peer takes it in its round;
- both changed it, to the same value: nothing to do;
- both changed it, and one commit contains the other: the descendant
  stays (a fast-forward);
- one side deleted it and the other moved it: the move wins;
- otherwise it is a **conflict**. The commit with the later committer
  time wins, then the greater object ID, so both machines pick the same
  one. The winner is the ref's value on both. The loser is written to
  `refs/psync-conflict/<peer ID>/<ref>`, where the peer is the machine
  the losing value was on, and `<ref>` is the short name of a branch
  (`main`) or the path below `refs/` of anything else (`tags/v1`).

A conflict ref is an ordinary ref: it replicates, keeps the losing commit
reachable for `git gc`, and shows in `git log --all`. Resolving the
conflict is a merge or a rebase, followed by deleting the ref
(`git update-ref -d`), which replicates too. `Engine.Conflicts` lists
them.

- With more than two machines, a losing value can reach a machine through
  a peer that did not make it; the ref then carries that peer's ID. A
  loser that is already kept under any conflict ref is not kept twice.
- A second loser for the same name replaces the first only if it contains
  it; otherwise it is written to `<ref>-<first 12 digits of its ID>`.
- A symbolic ref, such as `HEAD`, has no loser to keep. When both
  machines pointed it somewhere else, a branch beats a detached `HEAD`,
  and otherwise the greater target name wins.
- `HEAD` is replicated because the working tree is: after a checkout on
  one machine the files on the other are those of the new branch.
- `refs/bisect/`, `refs/worktree/` and `refs/rewritten/` belong to one
  working tree and are not replicated.

## Stashes

`refs/stash` is not replicated as a ref. The entries of its reflog are
merged as a set, three ways like refs: an entry only one side has is new
if the base does not know it, and was dropped by the other side if it
does. So a stash made on any machine shows on all of them, and a stash
that is dropped or popped goes away on all of them. The merged entries are
ordered by their time, and `refs/stash` is set to the newest.

The reflog is rewritten under the lock of `refs/stash`, taken the way git
takes it: `refs/stash.lock` created with `O_EXCL`. The new value is
written into the lock file, which is renamed over the ref.

## Locks

psync never checks for a lock and then writes. Ref updates go through
git, which takes `<ref>.lock` and `packed-refs.lock` itself; the stash is
written under a lock psync takes the same way. When a lock is held by
something else the round fails and is tried again.

A lock file older than `Options.StaleLockAge` (15 minutes) that blocks a
round is logged once. psync never removes one.

What `psync status`, MCP's `status` tool and the desktop app show as stale
locks is a separate, wider check in `internal/status`: any `*.lock` in a
project's `.git` (objects and `modules` excepted) older than ten minutes
(see [status.md](status.md#psync-status)). `Engine.StaleLocks`, which
looks at `HEAD.lock`, `index.lock`, `packed-refs.lock`, `config.lock`,
`shallow.lock` and every `*.lock` below `refs/` with the 15-minute age,
is not exposed by any command.

## What is not supported

- **reftable.** A repository that stores its refs in the reftable format
  is detected by its `reftable` directory, logged, listed by
  `Engine.Unsupported`, announced to peers as unsupported, and left
  alone. Its config, hooks and info still travel as files.
- **Paused projects.** The repositories of a project this machine paused
  are announced as unsupported, with the reason `paused`, and a peer's
  state of them is not merged until the project resumes. Pausing or
  resuming makes the engine read them again at once (`ProjectChanged`).
- **Linked worktrees and submodules.** Their `.git` is a file, and
  `.git/worktrees` and `.git/modules` are local.
- **Repositories with different object formats** on the two sides are not
  merged.

## Current limitations

- Conflict refs are listed over MCP (`list_conflicts`, see
  [mcp.md](mcp.md)), but not by `psync conflict list` or the desktop app.
  Unsupported (reftable) repositories are only logged; no command lists
  them.
- Negotiation is a single round: the receiver's haves go with its wants.
  Two histories whose common commits are not among the newest two
  thousand of the receiver find none, and the pack then holds the whole history of the
  wanted refs.
- A ref name that cannot exist next to another (`a` and `a/b`) fails the
  whole transaction, so one such pair holds up the other refs of that
  repository until it is resolved.
- git's own writes into a repository are not announced to the watcher, so
  the events of a round count as activity. The project is active anyway:
  a peer changed it.
