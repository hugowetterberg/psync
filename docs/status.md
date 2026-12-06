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
  inactive, dormant, opted out, or unknown before the activity manager has
  picked the project up), when it entered the state, when it is next scanned
  (resting projects), the paired peers and whether each has the project in
  sync, and the number of open conflicts. A folder without a `.psync`
  directory is shown as not available; nothing is scanned or synced there.
- **Demoted directories** under their project, with the reason: a demotion
  rule (and which), too many data files, or the watch limit. Demotions are
  worked out when a project is active, so a resting project lists none.
- **Conflicts**: the unresolved ones, with the peers that made the losing
  and the winning version.
- **Stale locks**: regular files named `*.lock` in a project's `.git`
  directory (the object store and `modules` are not searched) older than
  `status.DefaultStaleLockAge`, ten minutes. They are only reported, never
  removed. Tests tune the age with `daemontest.WithStatus`.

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

Registering a folder refuses a path that overlaps an existing folder, an ID
that is registered at another path, and a directory that Syncthing still
manages (see [first-sync.md](first-sync.md#moving-a-folder-from-syncthing)).
It prepares the folder's `.psync` directory, starts watching it, and has
the sync engine scan it at once; the folder takes part in sync when that
first scan is done (see [first-sync.md](first-sync.md#the-first-scan)).
