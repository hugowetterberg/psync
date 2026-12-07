# Rules

How psync keeps ignore rules, demotion rules and large-file approvals, and
how it replicates them between peers: what `internal/rules` and
`internal/rulesync` do, and where they stop short.

Rules live in the database, never as files in the trees, and are edited
with `psync rules`, in the desktop app or over MCP. **`.gitignore` is not
honoured**: a file git ignores, such as an `.env`, still syncs unless a
psync rule ignores it.

## Kinds and tiers

A rule is one gitignore-syntax pattern, matched against paths relative to
a project's root.

- **ignore**: the path is not synced. A path that is already tracked when
  a rule starts to match it is untracked: its index row is removed without
  a tombstone, so every peer keeps its copy and nothing is deleted.
- **demote**: the directory is polled every 5 minutes instead of being
  watched with inotify.
- **approve**: a large-file approval. A file larger than the large-file
  limit (100 MiB, `rules.DefaultLargeFileLimit`) is synced only when an
  approval in its project matches it. Approvals live in the project tier
  only.

Ignore and demotion rules sit in three tiers, global, parent folder and
project, above a built-in defaults layer that ships with the binary. The
last matching rule wins, with the layers in that order, so a project rule
`!node_modules/` re-includes what the defaults ignore. A path inside an
excluded directory stays excluded.

The defaults (`rules.Defaults`) ship with the binary rather than as seeded
rows, so a release that changes them never looks like an edit that
conflicts with yours. They ignore dependency trees (`node_modules/`, `.venv/`),
which are regenerated in seconds, run to tens of thousands of files and hold
platform-specific binaries, and what Syncthing leaves behind (see
[first-sync.md](first-sync.md#moving-a-folder-from-syncthing)), and demote
vendored dependencies and build output (`vendor/`, `target/`,
`.terraform/`, `.gradle/`, `.next/`).

## Promotion

A rule can be promoted to a broader tier: a project rule to its parent
folder or to global, a parent folder rule to global
(`rules.Store.Promote`). Promotion is an edit of the rule, not a new one:
it keeps its ID, kind and pattern, its version is bumped as any local
change's is, and it replicates like any other edit. A project rule moved
to the folder tier goes to the project's own parent folder. The rule goes
to the end of the target scope, where it takes precedence over the rules
already there.

Any other move is refused with `rules.ErrInvalidPromotion`: to the tier
the rule already has, to a narrower one, or to the defaults. Approvals
belong to a project and cannot be promoted.

The history records a promotion as an `edit` whose snapshots show the
scope before and after it. Undoing it puts the rule back in its old scope
at its old position. If another rule has taken that position since, as a
rule added to a project after one was promoted out of it does, the
restored rule goes to the end of the scope instead of tying with it.

## Replicated rows

Every rule is a row of the `rule` table with a **version vector**, as an
entry of the index has: for each peer that changed the rule, the counter
of its latest change, taken from the shared `index_seq`. The row also
records when (`modified_ns`) and by which peer (`modified_by`) its
version was made, and its local sequence number (`seq`), which is what
peers follow.

- A local change sets this machine's counter to a fresh sequence number.
- Deleting a rule leaves a **tombstone** (`deleted = 1`).
- Rows from before replication (`seq = 0`) are stamped with a version when
  the daemon starts.

Merging a row a peer sent:

- equal to or older than the local row: skipped;
- newer: it replaces the local row;
- concurrent: an edit beats a delete, then the newer `modified_ns` wins,
  then the higher `modified_by`. The winner takes the merged version
  vector. Every peer computes the same result, so they converge without a
  further round.

A tombstone for a rule this machine never had is kept too, so that the
rule cannot arrive later from a third peer and come back.

Rule changes are committed with `synchronous = FULL`: a merge that a power
loss undid after the peer had been told about it could keep a deleted rule
alive.

## The stream

Rules travel on the peer listener, in `psync.peer.v1.RuleSyncService`,
which is mounted with `peering.Service.HandleApproved`: only an approved
certificate reaches it. Every peer follows every paired peer:

- `Follow` sends every row, tombstones included, whose sequence number is
  after the follower's cursor, in batches of up to 500, and then keeps the
  stream open and sends each later change as it is committed. The cursor
  names the followed peer's index ID (the `index_id` file sync uses); a
  follower whose cursor names another index gets everything again.
- The follower merges each batch, records the cursor in `rule_peer`, and
  calls `Ack` with it, and with its own index ID and highest sequence
  number. The rows it merged got sequence numbers of its own, and it
  sends them back.
- A tombstone is dropped once every paired peer has acknowledged a
  sequence number at or beyond it, and this machine has received that
  peer's rows as far as the peer had got when it acknowledged. Until
  then the peer may still be sending an older version of the rule, merged
  before the deletion, which without the tombstone would come back as a
  rule this machine never had. A peer that does not report its own
  position (an older build) is not waited for. With no paired peer,
  tombstones are dropped at once. Forgetting a peer removes its acknowledgement and ends
  its streams.

A peer that answers `Unimplemented` is asked again at the next dial
interval (`rulesync.Options.DialInterval`, 15 s). Rule sync needs peer
protocol 2, like file sync, and did not raise the protocol version.

Rules are replicated to every paired peer, including rules for parent
folders a peer does not have, so that a peer that adds the folder later
has them.

## When a rule changes

`rules.Store.OnChange` tells the daemon about every committed change to
what a rule says, local or from a peer. The daemon then:

- has the activity manager reload the rules of every project the changed
  scope covers and scan it (`activity.Manager.RulesChanged`). An active
  project is watched again by the new rules. The scan untracks what a new
  ignore rule matches, and picks up what a removed one no longer matches;
- tells file sync to look at the index.

## Large files

File sync holds back a live file over the limit when no approval matches
it: it is stamped with a version as usual, but left out of the index
updates sent to peers. An approval that releases such a file gives its
index entry a new sequence number in the transaction that adds the
approval, so file sync stamps and sends it like any local change. The
approval covers later versions and new files that match.

`rules.Store.PendingLargeFiles` lists the files held back on this machine.
Paths in `.git` are never held back.

## History

Every change to a rule or an approval is a row of `rule_history`, with a
snapshot of the rule before and after it: local changes with the caller
that made them (`cli`, `app`, `mcp`), changes from a peer with that peer's
ID. A merge that changes only a version is not recorded.

`rules.Store.Undo` puts a rule back to what it was before a change, as a
new local change that replicates and is recorded in turn (as an `undo`
naming the change it undid). It refuses when the rule has changed since
the change it undoes, and when that change has been undone already.
Undoing a deletion whose tombstone has been released brings the rule back
under its old ID with a fresh version.

## Local API and CLI

The local API's `psync.local.v1.RuleService` lists, adds, edits, promotes
and deletes rules, lists the history and undoes a change, and lists the
pending large files. `--folder` (and the API's `folder` fields) take a
parent folder's shared ID or its local path.

```
psync rules list [--kind ignore|demote|approve] [--folder F [--project P]]
psync rules add [--kind ignore|demote] [--folder F [--project P]] <pattern>
psync rules approve --folder F --project P <pattern>
psync rules edit <id> <pattern>
psync rules promote <id> --to folder|global
psync rules rm <id>
psync rules history [--rule <id>] [--limit N]
psync rules undo <change>
psync rules pending [--folder F] [--project P]
```

Rule IDs may be shortened to any prefix only one rule has.

## Current limitations

- The large-file limit is set by `daemon.Options.LargeFileLimit` only;
  there is no flag for it.
- A directory a peer deletes can take a held-back large file in it into
  the trash, because the peer has acknowledged the sequence number the
  file was skipped at.
