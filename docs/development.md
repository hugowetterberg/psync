# Developing psync

Conventions for working on psync. Extend this file when a change sets a new
one. What the system is and how its packages fit together is in
[architecture.md](architecture.md); this file is about how to change it.

## Checks

```
go vet ./...          # also the compile check; never build binaries into the tree
go test ./...
golangci-lint run
gofmt -l .            # must print nothing
```

`golangci-lint run` does not check formatting, so a file can pass it
unformatted; `gofmt -l .` is the check that catches it.

GitHub Actions runs them on every push: `.github/workflows/test.yaml` the
pure-Go build of the daemon and `go test ./...`, and `lint.yaml`
golangci-lint (pinned to v2.15, with its default linters) and the
formatting check.

`CGO_ENABLED=0 go build -o /dev/null ./cmd/psync` must keep working: the
daemon and CLI are pure Go. Only `cmd/psync-app` (the desktop app) may use
cgo, and nothing under `cmd/psync` may import it or its GUI dependencies.
`TestNoGUIInDaemon` in `internal/app` checks that `cmd/psync` and
`internal/app` depend on neither Fyne nor GL.

`go vet ./...` and `go test ./...` compile `cmd/psync-app`, so they need cgo
and the GL and X11 headers ([desktop-app.md](desktop-app.md) lists them).
The first compile of Fyne's GL driver takes a few minutes; the build cache
makes later ones quick.

Four tests are opt-in, because they touch the machine rather than temporary
directories:

- `PSYNC_TEST_JOURNAL=1 go test ./internal/logging` writes an entry to the
  real journald and reads it back with `journalctl`.
- `PSYNC_TEST_TREE=<dir> go test ./internal/scanner -run TestRealTree`
  scans a copy of a real parent folder, such as part of `~/Projects`
  copied with `cp -a`. It checks the index against an independent walk,
  that a rescan hashes nothing, and that edits are found. It creates
  `.psync` in the copy and a scratch file in one project, so never point it
  at the original.
- `PSYNC_TEST_SYSTEMD=1 go test ./cmd/psync` builds the binary, installs a
  uniquely named copy of the shipped user unit in
  `$XDG_RUNTIME_DIR/systemd/user`, and checks that the daemon starts under
  it, creates its database, logs natively to the journal, and is refused,
  without a restart loop, on a newer schema. It removes the unit afterwards.
- `PSYNC_TEST_FIRST_SYNC_TREE=<dir> go test ./internal/filesync -run
  TestFirstSyncRealTree` copies a real parent folder, such as
  `~/Projects`, twice into the temporary directory (it only reads the
  original), pairs two daemons on the copies, and checks that only the
  files it made differ are transferred. Point `TMPDIR` at a disk with room
  for two copies, and keep its path short: sockets live there too, and a
  socket path is limited to 107 bytes.

`go test ./internal/filesync -run '^$' -bench BenchmarkStatusLargeFolder`
measures what the desktop app's status calls cost the daemon:
`GetSyncSummary`, which `WatchSyncSummary` repeats on every change, and
`GetStatus` against two paired daemons sharing a
folder of 151 projects and 100,000 files (`PSYNC_BENCH_FILES` scales it).
Besides the time per call it reports `cpu-ms/op`, the CPU the whole
process spent per call, which counts the work a call sets off in the
background. Building the tree and the first sync take about a minute.

`go test ./internal/watch` provokes a real inotify queue overflow by
creating some 20,000 empty files in a temporary directory; `-short` skips
it.

## Layout

[architecture.md](architecture.md#packages) maps every package onto the
system. The conventions that go with the layout:

- `cmd/psync` is `main` only; it calls `internal/cli`. `cmd/psync-app` is
  the desktop app's flags and its Fyne app with the GL driver.
- `internal/cli` is the command tree (urfave/cli v3). One function per
  command, returning `*cli.Command`, wired into `Command()` in
  alphabetical order. Every command shares the package's namespace, so
  name a helper after its command (`writeRuleHistory`, not
  `writeHistory`) rather than after what it does in general.
- `internal/daemon` owns the daemon's lifecycle. Subsystems hang off
  `Daemon` and are started in `Open` and stopped in `Close`. Each one
  shares the daemon's single `*sql.DB`, is exposed through an accessor
  (`Daemon.Index()`, `Scanner()`, `Activity()`, `Peers()`, `Sync()`,
  `Rules()`, `RuleSync()`, `Git()`, `Audit()`) for tests and later
  subsystems, and takes its tuning through one field on `daemon.Options`
  (`ScannerOptions`, `Peering`, `Activity`, `Sync`, `RuleSync`,
  `LargeFileLimit`, `Git`, `Status`) rather than through new `Open`
  arguments. `Git()` is nil when the git binary is missing. `Close` stops
  subsystems before closing the database.
- `internal/appui` imports Fyne but not `fyne.io/fyne/v2/app` (the GL
  driver), so its tests run on Fyne's test driver.
- `internal/watch/watchtest` wraps a real watcher to provoke the watch
  limit, dropped events and overflow in tests.
- `internal/gen` is generated protobuf and Connect code. Never edit it.

Nothing is global: no package-level state beyond constants and embedded
files, so several daemons can run in one test process.

## Configuration, flags and environment

Every flag has a `PSYNC_*` environment variable named after it
(`--state-dir` is `PSYNC_STATE_DIR`). Flags that locate an instance are
global, on the root command:

- `--state-dir`, `PSYNC_STATE_DIR`: default `$XDG_STATE_HOME/psync`, then
  `~/.local/state/psync`. Kept at `0700`; the daemon tightens a looser mode
  and logs a warning.
- `--config-dir`, `PSYNC_CONFIG_DIR`: default `os.UserConfigDir()/psync`.
  Kept at `0700`. Nothing reads it.
- `--socket`, `PSYNC_SOCKET`: default `$XDG_RUNTIME_DIR/psync/psync.sock`,
  then `psync.sock` in the state directory. The socket directory is kept at
  `0700` and the socket at `0600`.

Listener addresses follow the same pattern and these names, so that tests
can put each instance on its own ports (`127.0.0.1:0` works for tests that
read the bound address back from the daemon). They are flags of
`psync daemon`, not global ones, and land in `config.Config`:

- `--mcp-addr`, `PSYNC_MCP_ADDR`: default `127.0.0.1:8485`.
- `--peer-addr`, `PSYNC_PEER_ADDR`: default `:8486` (`config.PeerAddr`).

Any test that starts a daemon through the CLI passes
`--peer-addr 127.0.0.1:0 --mcp-addr 127.0.0.1:0`, so it never collides
with a real daemon. `daemontest` does the same for both, and an instance's
MCP endpoint is `inst.MCPURL()`.

Parent folders are registered in the database rather than in flags, so a
test instance gets its own folders by having its own state directory.

`config.Config` holds the resolved locations; `Resolve()` fills in
defaults and makes paths absolute. Add new locations there, not as ad hoc
`os.Getenv` calls.

The daemon holds an exclusive `flock` on `<state>/psync.lock`, so two
daemons never share a state directory. A socket that answers is refused as
in use; a socket file that doesn't answer is removed as stale.

## Logging

`log/slog` throughout. Pass a `*slog.Logger` down explicitly; never use
`slog.Default()` in daemon code.

`psync daemon --log-format` is `auto` by default: the native journald
protocol when stderr is the journal stream systemd set up (`JOURNAL_STREAM`),
text on stderr otherwise. `journal`, `text` and `json` force a format.
`--log-level` is `debug`, `info`, `warn` or `error`.

In the journal every attribute is a field: the key upper-cased, other
characters than `[A-Z0-9_]` turned into `_`, groups joined with `_`. So
`logger.Info("applied migration", "migration", id)` can be found with
`journalctl --user -u psync MIGRATION=<id>`. Use `snake_case` keys, and
`err` for errors.

## Database

modernc.org/sqlite (pure Go), opened by `db.Open` with WAL, foreign keys, a
10 s busy timeout and `BEGIN IMMEDIATE` transactions. Use `STRICT` tables.

A query that runs often must not walk a whole table: `entry` holds a row
for every file of every parent folder, hundreds of thousands of them on a
real machine. Check new queries with `EXPLAIN QUERY PLAN` against a
database of that size, and look for `SCAN` where a `SEARCH` was meant.
The daemon never runs `ANALYZE`, so SQLite picks indexes without
statistics; where it picks badly, pin the index with `INDEXED BY`, as
`store.changedProjects` does. Asking about every project of a folder is
one grouped or correlated query, not a query per project
(`store.folderProjects`).

### Migrations

Migrations are embedded SQL files in `internal/db/migrations`, named
`YYYYMMDDHHMMSS_slug.sql` with a UTC timestamp, the slug in lowercase
`[a-z0-9_]`. A misnamed `.sql` file is an error, not ignored.

The daemon runs them at startup, a deliberate exception to "services never
migrate themselves" (see [architecture.md](architecture.md#migrations) for
why). `db.Migrate`:

1. records applied migrations by ID in `schema_migrations`, as a set;
2. refuses the database with `db.ErrSchemaTooNew` if it holds an ID the
   binary does not embed, before changing anything. The CLI exits with
   status 3, which the unit's `RestartPreventExitStatus` treats as final;
3. takes a `VACUUM INTO` backup in `<state>/backups/` before applying
   anything to an existing database, and keeps the newest five. A freshly
   created database is not backed up;
4. applies each pending migration in its own transaction, together with its
   `schema_migrations` row, in ID order.

Because applied migrations are a set, not a version number, migrations
written on parallel branches merge without renumbering: give yours the
timestamp of when you write it, and each branch's migration is applied
wherever it is missing. A migration that sorts before one already applied
is still applied (and logged as out of order). So a migration must not
depend on another branch's unmerged migration, and must make sense applied
after any migration written at the same time. Never edit a migration once
it has been merged; add a new one.

Test upgrades with `db.OpenOptions.Migrations` or
`daemontest.WithMigrations`, passing a `fstest.MapFS`.

## Index and scanning

- Tree I/O goes through `os.Root`, never through plain paths, and every
  name read from a tree passes `pathsafe` before it is indexed or used.
  Symlinks are never followed, not even as the ancestors of a subtree scan.
- A scan only runs on a parent folder whose `.psync` directory exists
  (`scanner.PrepareFolder` creates it). Without it the scan is refused
  with `scanner.ErrFolderNotPrepared`, so an unmounted disk never turns
  into tombstones. For the same reason, a directory that cannot be read
  keeps its index entries.
- An entry's `seq` changes only when its content, kind or existence does.
  A stat-only change rewrites the row and keeps the `seq`, so replication
  follows `seq` without seeing touched files.
- Sequence numbers come from `index.NextSeq` and `index.ApplyTx`, which
  take them from the `index_seq` row. They are never reused and never
  start over, because they double as version counters. Do not derive one
  from `max(entry.seq)`.
- Code that writes entries together with other rows uses `index.ApplyTx`
  inside its own transaction.
- A path a rule newly ignores is untracked (its row removed, no
  tombstone); a path that went away gets a tombstone.
- `indexed_ns` comes from the filesystem's clock: the scan writes
  `<parent>/.psync/clock` and uses its mtime, as git uses the index file's
  mtime for the racy-timestamp rule.
- Scans run one at a time per `Scanner`, on a locked OS thread in the idle
  I/O class. Database writes are handed to another goroutine, so they do
  not run in the idle class while holding the write lock.
- Tests turn the rate limits off with `scanner.WithByteRate(0)` and
  `scanner.WithFileRate(0)`; `daemon.Options.ScannerOptions` passes them
  to a daemon. A first scan has its own limits, off by default;
  `scanner.WithFirstScanByteRate` and `WithFirstScanFileRate` set them, as
  to make a first scan slow.

## Activity and watching

- `activity.Manager` (`Daemon.Activity()`) owns the watcher and decides
  when projects are scanned; nothing else adds watches. It is tuned
  through `daemon.Options.Activity` (`daemontest.WithActivity`): every
  timeout and interval of the state machine, the event settle time, the
  watch budget and the data-file threshold are fields there.
- Activity state lives in `project_activity`, written on every state
  change and at most once a minute for an active project's last activity.
  Demotions and watches are not stored; they are worked out again when a
  project becomes active.
- The first complete scan of a project indexes everything as new, and is
  not activity. Projects the manager has not seen before start inactive,
  with their first scan spread over the first `FastInterval`.
- Code that changes anything other than the index in response to
  something outside the tree must tell the manager:
  - before writing into a tree, call `ExpectWrite(path)`, and the
    function it returns once the file is in place (after the rename).
    `RecordWrite(path)` alone records a write, or a removal, that is
    already complete, where no event can race it. Without this, psync's
    own writes look like the user's;
  - a change received from a peer, or an agent asking for a project, is
    `MarkActive(folder, project, reason)`. That is also how a project
    directory psync itself created gets registered, since its creation is
    suppressed as an echo;
  - an echo is neither activity nor a reason to scan, but a directory
    psync created in an active project is still watched, so that what the
    user does in it later is seen;
  - after registering a parent folder, `SyncFolders` starts watching it
    right away instead of on the next tick.
- Tests drive the state machine with a fake clock (`Options.Now`), zero
  `Jitter`, a long `TickInterval`, and explicit `Evaluate` calls.
  `Options.OnScan` reports every scan the manager runs, which is how
  tests wait for one. Events are handled in order, so a test that needs
  to know an event was ignored makes a later, visible change and waits
  for that.

## File sync

[file-sync.md](file-sync.md) describes what the engine does. For working
on it:

- **The order of an apply is the contract**: temporary file, intent row
  (committed with `store.durableTx`), rename, flush, index commit. A change
  that writes an index row for a path before the flush that covers it, or
  moves something into a tree without an intent row, breaks crash safety.
- **A path with an intent row is not a local change.** Anything that
  stamps, announces or releases entries excludes paths that have one, and
  code that removes an intent without committing the entry calls
  `touchUnstamped`, so that a real local change made meanwhile is seen
  again.
- **Tree writes go through `internal/treefs`**, never through paths, and
  never through `os.Root`, which follows symlinks that stay inside the
  root.
- **Tell the engine about index changes** with `Engine.Notify()`. It also
  polls the sequence number (`Options.PollInterval`, one second by
  default), so nothing is lost without the call, only delayed.
- **The daemon joins file sync to the activity manager**: it sets
  `filesync.Options.ExpectWrite` to `activity.Manager.ExpectWrite` and
  turns `Options.OnApplied` into `MarkActive(..., ReasonPeer)`. An apply
  announces the project directory, every parent directory it may create
  and each path it changes; the action's own path is done right after its
  rename, the directories when the batch is. A new way of writing into a
  tree goes through the same hook. Restoring from the trash and resolving
  a conflict do not, so their writes count as the user's activity (see
  [file-sync.md](file-sync.md#current-limitations)).
  `TestPeerChangesActivateWithoutEchoes` covers the contract.
- **Failpoints** (`filesync.Fail*`, `Options.Failpoint`) stop the engine
  dead between the steps of an apply, without any cleanup. A test then
  stops the daemon, damages the tree the way a power loss would, and
  starts the daemon again; see `crash_test.go`. A new step in the apply
  gets a failpoint and a test.
- **A parent folder syncs only after its first complete scan**
  (`filesync.Engine.FolderReady`, the `folder_first_scan` table). The
  engine runs that scan itself, from its dial loop, so a folder registered
  by any means is picked up; code that registers a folder calls
  `Engine.Wake()` to start it at once. Anything that builds a hello, or
  announces, or accepts a peer's update, goes by `session.listed`, never by
  the folder list alone. See [first-sync.md](first-sync.md).
- The test harness in `harness_test.go` starts peers that share one parent
  folder (`startPeer`), pairs them (`pairAll`), scans and waits for equal
  trees (`converge`), and makes changes neither peer has seen of the other
  (`diverge`). `startPeerAt` takes scanner options, such as a first-scan file rate
  that makes the first scan slow, and `convergeExcept` compares the trees
  without the paths it is told to skip. A peer keeps its port across
  restarts, because the others know it by address.
- **A path leaves the tree before its batch commits.** A deletion or an
  overwrite renames the old file into the trash, and the trash row,
  like the index row, lands in the batch's commit after the flush. A
  test waits for the record it is about to read (the trash listing, the
  index entry), never for the file to disappear.
- `PSYNC_TEST_DEBUG=1` shows debug logs, including how long each step of
  every applied batch took.
- `TestManySmallFilesThroughput` reports throughput; `PSYNC_BENCH_FILES`
  sets the number of files. Test directories are on tmpfs on most
  machines, where `syncfs` is free; set `TMPDIR` to a directory on a real
  disk for numbers that mean something:

  ```
  TMPDIR=/var/tmp/psync-bench PSYNC_BENCH_FILES=20000 \
      go test ./internal/filesync -run TestManySmallFilesThroughput -v
  ```

  `internal/filesync/testdata/syncthing-bench.py <files> <size> <dir>`
  times the same workload between two local Syncthing instances.

## Rules

[rules.md](rules.md) describes what rules do and how they replicate. For
working on them:

- **Every change to a rule goes through `rules.Store`**, never through SQL
  on the `rule` table: the store gives it a version, records it in the
  history, releases the large files an approval covers in the same
  transaction, and tells the listeners. A local change takes an
  `rules.Actor` naming the caller (`cli`, `app`, `mcp`); the plain `Add`
  and `Delete` record `local`.
- **A subsystem that caches rules registers with `Store.OnChange`** (or is
  told by the daemon's listener, as the activity manager is through
  `RulesChanged`). The scanner and file sync load rules afresh for every
  scan and batch, and need nothing.
- `Store.Changed()` is closed at every committed change to a rule row,
  versions included; the Follow stream waits on it.
- Version vectors in `rules` are a copy of file sync's: `filesync`
  imports `rules`, so the dependency cannot go the other way.
- Tests of merging use two stores on two databases and move rows with
  `RowsAfter` and `Merge` (`internal/rules/replica_test.go`); tests of
  replication run daemons (`internal/rulesync/rulesync_test.go`).
  `rules.WithClock` makes the times that decide concurrent edits
  deterministic.

## Git sync

[git-sync.md](git-sync.md) describes what the engine does. For working on
it:

- **git is only ever run through `repo.command`**, which sets `GIT_DIR`
  and `GIT_WORK_TREE`, drops inherited variables that would point git
  elsewhere, and turns hooks, fsmonitor and auto-gc off. Never run git
  with a repository's own hooks on a peer's behalf, and never let a psync
  command start a gc: gc is each machine's own.
- **Nothing from a peer reaches git unchecked.** Ref names and values
  become lines on git's standard input; `validRefName`, `validRefValue`
  and `isOID` are what stands between a peer and an injected command.
  A repository path from a peer goes through `checkKey` and `resolve`,
  and only repositories this machine's scan found are served.
- **Writes take git's locks**: refs through `git update-ref`, the stash
  through `lockFile`, which creates `<file>.lock` with `O_EXCL` as git
  does. Never test for a lock and then write, and never remove a lock.
- **The order of a round is the contract**: objects, then the working
  tree (`Options.WaitWorktree`), then refs, then the index. A ref never
  points at an object that is not installed, and the checked-out branch
  never moves ahead of its files.
- **The merge is pure**: `mergeRefs` and `mergeStash` take maps and a
  `history` interface, and are tested against a fake commit graph in
  `merge_test.go`, including that both machines reach the same result
  whichever merges first. A change to the rules goes there first.
- **Which paths are whose** is decided in two places that must agree:
  `filesync.gitLocal` (what file sync leaves alone) and
  `gitsync.refRelevant` (what makes git sync read a repository again).
- The daemon joins git sync to file sync and to the activity manager:
  `Options.WaitWorktree` is `filesync.Engine.WaitReceived`, and
  `Options.OnApplied` marks the project active.
- Tests run real git against repositories in temporary directories. The
  harness in `internal/gitsync/harness_test.go` sets `GIT_CONFIG_GLOBAL`
  and `GIT_CONFIG_NOSYSTEM` for the test process, so that neither the
  tests' git commands nor the daemons' pick up the configuration of
  whoever runs them (commit signing, hooks, templates). Any new test that
  runs git must do the same. `storage` runs a test against loose and
  against packed refs, and `sameRepo` waits for equal refs, stashes and a
  clean `git status` on every peer, then runs `git fsck`.

## Protobuf and Connect

- Sources live in `proto/`, one directory per package and version:
  `proto/psync/local/v1` for the local API, `proto/psync/peer/v1` for the
  peer API. Packages are `psync.<api>.v<N>`.
- `buf.yaml` lints with `STANDARD` and checks breaking changes with
  `WIRE_JSON`. Changes within a version stay additive, as the protocol
  version ranges require (see
  [architecture.md](architecture.md#peer-api-mutual-tls)).
- `go generate .` (from the repository root) runs `go tool buf lint` and
  `go tool buf generate`. buf, protoc-gen-go and protoc-gen-connect-go are
  `tool` directives in `go.mod`; never install them, and never use one from
  `PATH`. Commit the generated code in `internal/gen`.
- buf is pinned at v1.74.0, because later versions require a pre-release of
  google.golang.org/protobuf, and tool dependencies share the module graph
  with the daemon. Move it forward once buf depends on a released protobuf.
- Connect code is generated with the `simple` option: handlers take and
  return plain messages (`GetInfo(ctx, *GetInfoRequest)`). Request headers
  and peer information are available through
  `connect.CallInfoForHandlerContext`.
- Every Connect handler sets `connect.WithReadMaxBytes`; Connect has no
  default limit.
- The peer API (`internal/peering`) is HTTP/2 over TLS 1.3 with keepalive
  pings. Each peer service is mounted behind its own authorization
  middleware in `peering.Service.Handler`: `PairingService` is open to any
  certificate, everything else goes through `requireApproved`, which reads
  the database on every call. A new peer service gets its own
  middleware; the caller's identity is `peering.CallerFromContext`.
- `PairingService` is how peers that cannot otherwise talk learn of each
  other, so it never changes incompatibly, whatever the protocol version.
- A peer service added without raising the protocol version must
  handle `Unimplemented` from an older peer by trying again later, as
  `rulesync` does.
- The peer protocol range is `peering.ProtocolMin`..`ProtocolMax`. Raise
  `ProtocolMax` when a peer API change needs both sides to know about it,
  and `ProtocolMin` only when dropping support for an old version. Version
  2 added `SyncService`, version 3 `GitService`, version 4 the admin
  mount; a subsystem that needs a version checks the negotiated one before
  it dials (`filesync.MinProtocol`, `gitsync.MinProtocol`,
  `remoteadmin.MinProtocol`).
- A subsystem's peer service is mounted with
  `peering.Service.HandleApproved`, dials with `StreamClient` and
  `BaseURL`, and learns of a forgotten peer through `OnForget`. Approval is
  checked when a call starts, so a long-lived stream must end itself when
  its peer is forgotten.
- The local API (unix socket, plain HTTP/1.1) keeps to unary and
  server-streaming RPCs. Register its services in `localMux` in
  `daemon.listen`, and add a client to `localapi.Clients` (which
  `NewRemoteClients` then covers too).
- **The local API is mounted twice**: on the socket, behind the
  `remoteadmin.Forwarder`, and on the peer listener as the admin mount,
  with the `remoteadmin.Server` interceptor. A service registered in
  `localMux` is therefore remotely administrable by every peer granted
  admin, and needs nothing more for it. Something that must only ever be
  done on the machine itself goes in `remoteadmin.LocalOnly` (by
  procedure), or in `grantsAdmin` when only some requests of a procedure
  are (a flag on the message); tests in `internal/remoteadmin` cover both
  ends refusing it.
- Never wrap a handler reachable from a peer in the `Forwarder`, and never
  give the admin mount's handlers to the socket: the first breaks the
  single hop, the second skips the grant check and the audit log.
- Every place that calls a peer with this daemon's identity on a local
  caller's behalf carries a comment saying why that is safe (see
  `remoteadmin.Forwarder.forward`).
- A streaming handler on the local API ends when its context is
  cancelled; that is how a revoked grant cuts off a stream on the admin
  mount, so never run a stream's work on a context detached from the
  call's.

## Tests with several daemons

`internal/daemontest` starts daemons inside the test process:

```go
a := daemontest.Start(t, "a")
b := daemontest.Start(t, "b")

info, err := a.Client.Daemon.GetInfo(t.Context(), &localv1.GetInfoRequest{})
```

Each instance gets its own temporary state and config directories, and a
socket in a short directory under `os.TempDir()` (socket paths are limited
to 107 bytes). Logs go to the test output, tagged with the instance name.
Instances stop when the test ends, or with `Stop()`.

- `daemontest.WithConfig(cfg)` sets locations explicitly; empty fields get
  fresh directories. Restart an instance on its old state with
  `daemontest.Start(t, "a", daemontest.WithConfig(a.Config))` after
  `a.Stop()`.
- `daemontest.Open` opens without serving, for tests that expect startup to
  fail.
- Peer listeners bind `127.0.0.1:0`; `inst.PeerAddr()` and `inst.ID()`
  give the bound address and the identity. `daemontest.WithPeering`
  tunes the peer service (protocol range, pairing limits, intervals), and
  `daemontest.Pair(t, a, b)` pairs two instances through their local APIs
  as a user would. `inst.Daemon.Peers().Wake()` runs the connection loop
  now instead of waiting for its interval.
- CLI commands that need a terminal take it from the command's `Reader`;
  tests run them with `cli.MainWithInput`, and confirm prompts on a
  pseudo-terminal (`openPTY` in `internal/cli/peer_test.go`).
- `daemontest.WithActivity` tunes the activity manager, and
  `daemontest.WithScanner` passes scanner options, applied after the
  test defaults.
- `daemontest.WithSync` tunes file sync, `daemontest.WithGit` git sync.
  Test daemons dial peers every 200 ms, poll the index every 100 ms and
  retry a git round every 200 ms, and their scanners are not throttled.
- `daemontest.WithRuleSync` tunes rule replication; test daemons dial
  every 200 ms. `daemontest.WithLargeFileLimit` lowers the large-file
  limit, so that tests need not write 100 MB files.
- `daemontest.WithStatus` tunes what `psync status` reports, such as the
  age at which a lock file counts as stale.
- `localapi.NewRemoteClients(a.Config.SocketPath, b.ID())` gives clients
  whose calls `a` forwards to `b`, as `psync --remote` does; `b` must have
  granted `a` admin (`b.Client.Admin.GrantAdmin`). Tests that go around
  the forwarder, as a compromised peer would, dial the admin mount with
  `a.Daemon.Peers().StreamClient(b.ID())` and
  `peering.BaseURL(b.PeerAddr()) + remoteadmin.PathPrefix`.
- **Wait for a folder's first scan.** A harness that registers a parent
  folder with `Index().AddFolder` bypasses `FolderService`, so nothing
  wakes the engine: call `inst.Daemon.Sync().Wake()` and wait for
  `Sync().FolderReady` before the test starts asserting, or the first scan
  lands in the middle of it. A harness that registers the folder before
  the tree exists, and a test that then builds the tree, scans it
  (`peer.scan()`) before pairing: the first scan may have run on the empty
  folder, and an unindexed file the peer has looks new and is fetched.
- When a test changes a file and then expects a scan to find the change,
  let the peers settle on the previous version first: a peer fetching the
  old version finds it changed and makes the engine rescan that
  directory, which takes the change before the scan the test calls.
- **A daemon must stop before the directories it works in are removed.**
  Cleanups run last-registered first, so take a test's `t.TempDir()`
  before `daemontest.Start`, in the same test or subtest, whenever the
  daemon is given a folder there. A daemon shared by subtests outlives
  their temporary directories, and its scans write `.psync` into one
  while the cleanup removes it.
- A test that replaces the migrations keeps the real ones and adds to
  them: the daemon needs its schema to start.
- Extend `daemontest` with options as subsystems arrive (listener addresses,
  parent folders, pairing two instances), rather than repeating setup in
  each test.

## Desktop app

[desktop-app.md](desktop-app.md) describes the app. For working on it:

- **Logic goes in `internal/app`, layout in `internal/appui`.** An
  operation a view offers is a `Session` method, tested in
  `internal/app` against two daemons, once on the workstation and once on
  the headless peer through remote admin (`targets` in
  `harness_test.go`). `appui` only wires widgets to those methods.
- **Approving a peer, granting admin and opting out of a project take an
  `app.Confirmer`**, which the GUI answers with a dialog. Never pass one
  that answers by itself outside tests.
- **Admin is granted only locally**: `Session` refuses `GrantAdmin`,
  `RevokeAdmin` and the grant flags on a peer with `app.ErrLocalOnly`
  before calling, and the daemon refuses them too.
- **Calls to the daemon run off the UI goroutine** (`UI.Go`, `UI.act`),
  and touch widgets only through `UI.do`, which is `fyne.Do`. Fyne's test
  driver runs `fyne.Do` on the calling goroutine, so `appui` tests replace
  `do` with a lock that their own interactions take too (`newUI` and
  `onUI` in `appui_test.go`), and wait with `UI.Wait()`. Run them with
  `-race`.
- A view that needs data the local API lacks gets a new RPC, not a second
  way to the database: the app talks only to the socket.

## systemd

The user unit is `internal/systemd/psync.service`, a template rendered by
`psync systemd unit`. It is `Type=notify`: the daemon sends `READY=1` once
the database is migrated and the socket is listening, so
`systemctl --user start psync` returns only when the daemon is usable. See
[running.md](running.md) for installing it.

## MCP

[mcp.md](mcp.md) describes the server. For working on it:

- **Tools call the subsystems in-process**, as the local API services
  do, and change rules only through `rules.Store` with
  `mcpserver.Actor`. A tool that writes into a tree uses an existing
  engine method (`ResolveConflict`, `RestoreTrash`); never write files
  from the MCP package.
- **Nothing acts on a GET.** The server is stateless, so the SDK refuses
  GET and DELETE; anything mounted beside `/mcp` on the listener must
  keep to that, since `http.CrossOriginProtection` lets safe methods
  through.
- **No peer or admin tools**, and no tool that forwards to a peer.
- Tool results are typed structs with `json` and `jsonschema` tags; the
  SDK derives the schemas from them. Tests decode the structured result
  into the same exported types (`internal/mcpserver/harness_test.go`
  connects with the SDK's streamable HTTP client, as Claude Code would).
- Tests of the HTTP checks send raw requests (`http_test.go`); tests of
  the tools run two paired daemons, as `rulesync`'s do.

## Merging parallel branches

Work lands on `main` through `git merge --no-ff` of a `feature/` branch.
When a merge conflicts:

- `go.mod`: keep both sides' `require` and `tool` entries, then run
  `go mod tidy`. Never take one side's `go.sum` wholesale.
- Generated code in `internal/gen`: never hand-merge it. Merge the `.proto`
  sources, then run `go generate .` and commit the result.
- Migrations: they merge as a set (see [Migrations](#migrations)), so two
  branches only collide if they picked the same timestamp ID. Give the later
  one a new timestamp; never renumber a migration that is already on `main`.
- Additive lists that every subsystem extends (`daemon.Options`, the
  `Daemon` fields, `daemontest`'s options and its `daemon.Open` call,
  `localapi.Clients`, the mux in `daemon.listen`, `Command()`'s
  commands) conflict on nearly every merge: keep every side's entries,
  then `gofmt`. In `Serve` and `Close`, each subsystem keeps its own
  start, stop and close block.
- Two branches can each add a package-level name to the same package
  without a textual conflict; `go vet ./...` finds the clash.
- A branch that adds a field to a local API message, such as a state
  that replaces booleans, updates the readers of that message on its own
  branch only. After the merge, find the readers the other branch added
  (`grep` for the message's getters) and move them onto the new field,
  keeping the fallback for an older daemon, in a commit of its own.
- `gofmt -l .` after the merge: a branch can bring in an unformatted file
  without anything failing.
- Two branches can each raise `peering.ProtocolMax` to the same number
  without a textual conflict. Give the later one the next version, and
  move its subsystem's `MinProtocol` with it.
- A merge can turn a timing-dependent test flaky without failing it
  once. Run the packages the merge touched with `-count=10` or more.
- After the merge, run every check under [Checks](#checks), including the
  `CGO_ENABLED=0` build, and fix breakage in a separate commit on `main`.

## Commits

Commit messages start with a lowercase letter.
