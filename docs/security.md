# Security model

Who can do what to a machine running psync: how machines identify and pair
with each other, how the peer listener authorizes a call, what remote admin
lets a peer do, and how the local socket and the MCP listener are
protected. Read it before approving a peer, granting admin, or changing
anything that handles a request.

| Document | What it settles |
| --- | --- |
| [architecture.md](architecture.md) | The processes, the three listeners and the packages behind them. |
| [running.md](running.md) | The pairing commands, the peer listener's flags, file locations and modes. |
| [remote-admin.md](remote-admin.md) | Using remote admin, and the audit log. |
| [mcp.md](mcp.md) | The MCP tools. |
| [git-sync.md](git-sync.md) | What travels in a repository. |

This document does not describe the commands step by step; it says what
each boundary protects and where it stops.

## Trust in one paragraph

**An approved peer can run code as you.** It can write any file in the
parent folders you share with it, including `.git/config` (`core.fsmonitor`,
`core.sshCommand`, aliases), `.git/hooks`, Makefiles and `.envrc`. Syncing
repositories makes that inherent, so approving a peer is treated as
granting it your account, and everything below is built around keeping
approval deliberate and keeping unapproved machines out. Every approved peer
is trusted with every parent folder both machines have; there is no
narrower grant per folder or project. Rules replicate to every paired peer,
including rules for folders it does not have.

## Identities

Each machine generates an Ed25519 key on first start, `<state>/identity.key`
(mode `0600`, in a state directory kept at `0700`), and a self-signed
certificate for it, `identity.crt`. A machine is identified by its
**fingerprint**, the SHA-256 of the certificate's public key, shown in
base32 in blocks of four characters by `psync info`. There is no
certificate authority: peers pin each other's fingerprints. Losing the key
gives the machine a new identity, and its peers have to pair with it
again.

## Pairing (trust on first use)

Pairing is mutual: two machines are `paired` once each has approved the
other.

1. On A, `psync peer add <addresses>` connects to the first address that
   answers and shows the fingerprint the machine there presents. With
   `--id`, it is checked against the fingerprint you expect. You compare it
   with `psync info` on B and confirm. A then **pins** that fingerprint:
   from now on A trusts only that key at any of B's addresses, not
   whatever answers there.
2. A sends B a pairing request. B records it as pending, with A's
   fingerprint, and does nothing else with it.
3. On B, `psync peer accept` shows A's fingerprint for you to compare, and
   approves A once you confirm.

**Approval needs a person.** `peer add`, `peer accept` and `grant-admin`
refuse to run unless standard input is a terminal, and ask for a `y`; the
desktop app asks for a click in a dialog. Approval is not an MCP tool. An
agent's shell has no terminal, so an agent cannot approve a peer by
accident. The exception is `grant-admin --yes`, which grants admin to a
peer that is already approved without asking, for scripts: an agent that
runs it does so on purpose. This is a speed bump, not a wall: a program
running as you can allocate a terminal, and it can read your private key
anyway.

## The peer listener

The peer listener (`:8486`, every interface) speaks HTTP/2 over TLS 1.3 and
requires a client certificate, but **accepts any certificate at the TLS
layer**, since otherwise an unknown machine could not ask to pair.
Authorization happens on every request, at the RPC layer
(`internal/peering`):

- the caller is identified by the fingerprint of its client certificate;
- `PairingService.RequestPairing` is the only procedure open to an unknown
  certificate. It is rate limited per source address (a burst of 5, then
  one every 10 seconds) and in total (a burst of 20, then one every 2
  seconds), refused once 16 requests are pending, and a request not
  accepted within 7 days is dropped when the next one arrives;
- **everything else requires a peer this machine has approved, read from
  the database on every call** (`requireApproved`), so forgetting a peer
  takes effect on its next call. Long-lived streams (file sync, rule sync,
  git sync's watch streams, remote admin calls) are ended by the engines
  when the peer is forgotten;
- the admin mount additionally requires an admin grant, checked on every
  call (below).

When this machine dials a peer, it verifies the presented certificate
against the pinned fingerprint and refuses any other.

Requests are capped at 4 MiB per message (16 MiB on the admin mount).
Everything a peer sends is treated as hostile input:

- **every path goes through `pathsafe`**: no `..`, no absolute paths, no
  NUL bytes, no separators in project names, no case or Unicode variant
  of `.git` such as `.GIT/hooks`. Only files, directories and symlinks
  exist in the index; sockets and FIFOs are never indexed;
- **tree writes go through `internal/treefs`**, which opens each directory
  component with `O_NOFOLLOW` and never follows a symlink, so a synced
  symlink `p/x -> ~/.ssh` followed by a file `p/x/authorized_keys` cannot
  leave the tree;
- content is verified against its BLAKE3 hash before it is placed;
- ref names and values from a peer are validated before they reach git's
  standard input, a repository path must name one this machine's own scan
  found, and psync runs git with hooks, `core.fsmonitor` and auto-gc
  turned off, so a peer cannot make psync itself run a hook.

## Remote admin

A machine can let another one administer it over the peer connection; see
[remote-admin.md](remote-admin.md) for using it.

- **Admin is granted only on the machine being administered**, with
  `psync peer grant-admin` or `--grant-admin` when approving, both behind
  the terminal confirmation unless `grant-admin --yes` skips it. Granting and revoking admin, and the
  `--grant-admin` flags of `peer add` and `peer accept`, are refused when
  forwarded, so a compromised admin peer cannot mint further admins or lock
  the owner out.
- The grant is **checked on every call**, not once per connection.
  Revoking it, or forgetting the peer, cancels its calls in flight, open
  streams included, which end with `permission_denied`.
- **Forwarding is a single hop.** A daemon forwards only calls that
  arrived on its own socket; the admin mount refuses a call that asks to be
  forwarded again.
- Every remote admin call, refused ones included, is written to an audit
  log on the administered machine, naming the peer it came from
  (`psync audit`, the newest 10,000 calls kept).
- The forwarding daemon calls the peer with its own identity on behalf of
  whoever is on its socket. That is safe because only the user who owns
  the daemon can open the socket, and that user already holds the
  identity's private key. Every such call site says so in a comment.

An admin peer can do everything the local CLI and app can, approving and
forgetting the machine's peers included. Approving a peer remotely still
asks for a confirmation on the admin machine's terminal or in its app.

## The local socket

The local API is served on a unix socket, `$XDG_RUNTIME_DIR/psync/psync.sock`
(or `psync.sock` in the state directory), in a directory kept at `0700`,
with the socket at `0600`. It has no authentication of its own: **whoever
can open the socket is you**. Other users cannot reach it, and neither can
a sandbox that allows network access but not this path. That is why the
local API is on a socket rather than on loopback TCP, which every local
user and every networked sandbox can reach.

## MCP

The MCP server listens on loopback only (`127.0.0.1:8485`); the daemon
refuses to start with a non-loopback `--mcp-addr`. It has **no
authentication**. Because a browser page can send requests to loopback,
every request passes three checks before it reaches a tool:

- **`Host`** must be a loopback address or `localhost`, with the
  listener's port. A page on a DNS name rebound to 127.0.0.1 sends its own
  name and is refused (DNS rebinding).
- **`http.CrossOriginProtection`** wraps the whole listener: a non-GET
  request that a browser marks as cross-site (`Sec-Fetch-Site`), or whose
  `Origin` does not match `Host`, is refused.
- The MCP SDK's own DNS rebinding check stays on.

Browsers leave `Origin` out of simple GETs, image loads and navigation, so
**nothing on the listener acts on a GET**: the server is stateless, `GET`
and `DELETE` on `/mcp` are refused with 405, and every other path is 404.

What MCP lets a caller do:

- read everything: every project's status, conflicts, conflict losers and
  trash, deleted `.env` files included;
- change rules and approvals (recorded in the rule history as `mcp`, and
  undoable), restore from the trash, resolve conflicts, and trigger scans;
- nothing to do with peers: no pairing, no admin, no forwarding.

**Limitation: the loopback port is open to every process on the machine,
of every user.** On a machine shared with other accounts, another local
user can read and change what MCP exposes. psync does not check the
calling process's user.

## Files at rest

| Path | Mode | Holds |
| --- | --- | --- |
| `<state>` (`~/.local/state/psync`) | `0700`, tightened at start with a warning | database, backups, identity key |
| `<state>/identity.key` | `0600` | the machine's private key |
| `<parent>/.psync` | `0700` | temporary files, conflict losers, and the trash, which keeps deleted secrets for 30 days |

Nothing is encrypted at rest beyond what the filesystem provides; the
peer connection is encrypted with TLS 1.3.
