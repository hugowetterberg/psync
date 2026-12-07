# MCP

The daemon runs an MCP server for agents at `http://127.0.0.1:8485/mcp`.
Claude Code needs nothing but the URL:

```
claude mcp add --transport http psync http://127.0.0.1:8485/mcp
```

There is no certificate to trust and no authorization: any process on this
machine that can reach loopback can use it, whichever user it runs as (see
[security.md](security.md#mcp)). MCP is global, so a session sees every
project in every parent folder. Reads are not limited: an agent can read
every project's trash and conflict losers, deleted `.env` files included.

## The listener

`psync daemon --mcp-addr` (`PSYNC_MCP_ADDR`) moves the listener; the
default is `127.0.0.1:8485`. The daemon refuses to start with an address
that is not on loopback.

A browser page can send requests to loopback, so every request passes
three checks before it reaches a tool:

- The `Host` header must be `localhost` or a loopback address (such as
  `127.0.0.1` or `[::1]`) with the listener's port. A page served from a DNS
  name rebound to 127.0.0.1 sends its own name, and is refused with 403.
- The whole listener is wrapped in `http.CrossOriginProtection`: a
  non-GET request that a browser marks as cross-site (`Sec-Fetch-Site`),
  or whose `Origin` does not match `Host`, is refused with 403.
- The MCP SDK's own DNS rebinding check stays on.

The server is stateless: it keeps no sessions, so `GET` and `DELETE` on
`/mcp` are refused with 405, and nothing served on the listener acts on a
`GET`. Every other path is 404, including the OAuth discovery paths a
client probes first.

## Tools

A tool that works on a project takes either `path`, an absolute path of the
project or of anything inside it (an agent's working directory is enough),
or `folder` (the parent folder's shared ID or local path) and `project`.
A path that reaches the tree through a symlink is resolved. Conflict, trash
and rule IDs can be shortened to any prefix only one of them has.

| Tool | What it does |
| --- | --- |
| `sync_status` | The in-sync check: scans the project, then reports each peer |
| `sync_directory` | Scans one directory now, such as a demoted one, then reports as `sync_status` |
| `activate_project` | Makes a project active and rescans it |
| `status` | Peers, folders, projects, activity states, demoted directories, stale git locks |
| `list_conflicts` | File conflicts, and git refs that lost a conflict |
| `show_conflict` | Both versions of a conflicting file, with a unified diff |
| `resolve_conflict` | `keep-current`, `restore-loser` or `keep-both` |
| `list_rules` | Ignore, demotion and approval rules, optionally the defaults |
| `add_rule`, `edit_rule`, `delete_rule` | Change rules; recorded in the history as `mcp` |
| `promote_rule` | Moves a rule to a broader tier (`parent` or `global`); recorded as `mcp` |
| `rule_history` | The rule history, newest first |
| `list_trash`, `restore_trash` | The trash, and restoring from it |
| `list_large_files` | Files over the large-file limit that no approval covers |
| `approve_large_file` | Adds a project-tier approval; recorded as `mcp` |

There are no peer or admin tools. Approving a peer and granting admin need
a person, and remote admin is reachable through the local API only.

### The in-sync check

`sync_status` is what an agent calls when it has finished. It scans the
project first (`scan: false` skips that), so the agent's changes are
picked up without waiting for a scheduled scan, even in a resting project.
A scan that finds a change makes the project active, as any scan does.

Each peer is reported as:

- `in-sync`: it has every local version of the project renamed into
  place. The check does not wait for its `syncfs()`;
- `syncing`: it is online and still behind;
- `first-scan`: it is online, but the first scan of the parent folder is
  still running, on this machine or on the peer, and nothing of the folder
  syncs until it is done (see [first-sync.md](first-sync.md#the-first-scan));
- `unknown`: it is offline, so its state cannot be known;
- `not-sharing`: it is online but does not take part in the project (it
  lacks the parent folder or has opted out);
- `paused`: it is online but paused the project, and catches up when it
  resumes.

`in_sync` is true when no online peer that shares the project is behind
or in a first scan, and this machine's own first scan of the parent folder
is done; `first_scan` is set while it is not. While this machine has
paused the project, `paused` is set and `in_sync` is false. `all_peers_online` says
whether that covers every peer. With `wait_seconds`, the check waits for
`in_sync`, up to ten minutes, and reports `timed_out` if it ran out. It
waits only for peers that are online, with one exception: a peer seen in
a first scan is waited for while it is offline too, since the end of a
first scan reopens the streams and the peer is expected back at once.

The check covers file sync. Git refs and objects travel separately (see
[git-sync.md](git-sync.md)), and are not part of it.

A peer that has just received a file can briefly report the sender as
`syncing`, until the sender has acknowledged the peer's own index of it.

### Demoted directories

`sync_directory` scans one directory and everything below it, which is
what the 5-minute poll of a demoted directory would do, and reports the
demotions that cover the directory or lie inside it. It works on any
directory, demoted or not.

### Conflicts

`show_conflict` reads up to 1 MiB of each version and diffs them, from the
version in place to the loser. A version that looks binary (a NUL byte or
invalid UTF-8 near its start) gets no diff, only its size and hash. Two
versions more than a thousand lines apart in edits are shown as one
replacement. Git ref conflicts are listed, not resolved: resolving one is
an ordinary merge or rebase of its `refs/psync-conflict/...` ref.

### Rules and approvals

Rule changes go through the rule store as the actor `mcp`, so they
replicate, appear in `psync rules history`, and can be undone there or in
the desktop app. `approve_large_file` with only a `path` approves exactly
that file, as the anchored pattern `/<path>` with glob characters escaped.
