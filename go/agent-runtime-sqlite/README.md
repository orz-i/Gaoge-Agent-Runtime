# Embedded SQLite Kernel Store — experimental

An opt-in local SQLite adapter for the current
[Gaoge Agent Runtime](../agent-runtime) **six-state** Kernel API.

This experimental desktop adapter implements the native Agent Store and the
RunRelation Store. The Core and SQLite module versions must match.

The current development cohort is **beta.24** (unreleased); source consumers
must use matching Core and SQLite modules. The already published beta.23
tags are immutable. This module remains experimental; its exact release
and profile restrictions are described in the
[beta.24 upgrade notes](../../docs/releases/v0.1.0-beta.24.md).
No production support is implied by `go.work`.

**Schema v17:** initialize a fresh Profile. `OpenExisting` rejects earlier
layouts without rewriting them. Stop the previous writer only after draining
or quarantining its original obligations; retain or export its existing data.
Do not mix writers. There is no in-place upgrade in this pre-stable cohort.

## Minimal desktop example

From the repository root, initialize a private Profile directory and
**explicitly** create a new database once:

```shell
mkdir -m 700 /tmp/gaoge-stage1-profile
cd go/agent-runtime-sqlite
go run ./examples/embedded -init -db /tmp/gaoge-stage1-profile/runtime.sqlite
# Subsequent launches: reopen only; never silently replace missing data.
go run ./examples/embedded -db /tmp/gaoge-stage1-profile/runtime.sqlite
```

On Windows, run the example from the repository root using PowerShell 7.
Choose a new directory on local NTFS under the current user's profile.

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'GaogeRuntimeProfile'
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$acl = [Security.AccessControl.DirectorySecurity]::new()
$acl.SetSecurityDescriptorSddlForm("D:P(A;OICI;FA;;;$sid)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
[IO.FileSystemAclExtensions]::Create([IO.DirectoryInfo]::new($dir), $acl)
$db = Join-Path $dir 'runtime.sqlite'
go run ./go/agent-runtime-sqlite/examples/embedded -init -db $db
go run ./go/agent-runtime-sqlite/examples/embedded -db $db
```

The example uses a deterministic fixture Model, persists an Agent Run and
opens the same SQLite database from a new Store connection. `-init` fails
if the database path already exists; without it, missing databases fail
without creating a new file. It does not
send any real model request, require PostgreSQL/Redis, or run an
independent scheduler.

Direct SDK integration:

```go
// On explicit first enrollment only (private Profile dir must exist):
store, err := sqlite.CreateNew(ctx, "/path/to/profile/runtime.sqlite")
// On subsequent starts, use sqlite.OpenExisting(ctx, path) or
// sqlite.Open(ctx, path), which NEVER initializes a missing database.
if err != nil {
    return err
}
defer store.Close()
runtime, err := kernel.New(kernel.Dependencies{Store: store})
// Compose the app-selected Agent model/tools and call agent.NewRunner.
```

The adapter implements `kernel.Store` including `EventJournal` and
`TransitionOutbox`. `sqlite.NewRunRelationStore(store)` separately implements
the existing four-method `runrelation.Store` against the **same** SQLite
Profile and its existing connection. Compose it with `runrelation.New` when
needed. The adapter implements optional `runrelation.ReconciliationPager`
with at most 128 scanned relation keys per page and persistent delivery
watermarks. It does not itself execute parent Runs or persist Team/Workflow
definitions. A long-lived Scheduler may use `Reconcile`; a short-lived host
uses `ReconcilePage(ctx, cursor)`, stores the returned cursor in its scheduling
bookkeeping, and retries failed candidates after wrap. A queue must preserve
original job identity across restart; the pager does not replace a durable queue.
The SQLite `Store` owns closing the shared connection. It preserves the existing transition IDs
`runID:revision`, wakeup timestamps/generations and approval
Checkpoint semantics. The existing Agent `StartRun` emits an initial
durable wakeup, which is stored atomically with the Run.

## Encrypted desktop profiles

For a keyed database, pass `encrypted.WithKey(&key)` to `CreateNewWith` and `OpenExistingWith`. Import `go/agent-runtime-sqlite/profile/encrypted` from this module cohort. The host supplies a distinct 32-byte key for each database and keeps it available until the pool closes. The same connection opens the unpublished file, checkpointed database and subsequent pooled connections. The SQLite VFS encrypts database pages, rollback journals, WAL and disk-backed temporary data. The shared-memory WAL index contains coordination metadata. [Adiantum VFS](https://github.com/ncruces/go-sqlite3/tree/v0.38.0/vfs/adiantum)

A key for another database fails on the first schema read. Use explicit enrollment in a new private directory when switching from the plain format. Run `go test -count=1 -v ./go/agent-runtime-sqlite/profile/encrypted` from the checkout to exercise staging, recovery, and a file-backed temporary table with a read below the encryption layer.

## What is stored

The database is a **dedicated application Profile file**. The caller
must choose a protected path and handle temporary filesystem/key
unavailability separately from new-database initialization.

- `runtime_runs` — opaque authoritative Run / State / Checkpoint /
  Result and event head (six-state Kernel only). Experimental Stage 2 adds three small quarantine identity columns (**revision, generation, diagnosis**) in this existing Run row, not a separate quarantine table. The exact current diagnosis revokes the previous execution Epoch; all Native Acquire/Check/Apply paths reject it until trusted exact repair. No automatic Worker final-DLQ handoff or public repair endpoint is provided.
- `runtime_events` — append-only Kernel event journal; does not carry
  private Wakeup metadata.
- `runtime_ready_work` — in-database committed-transition projection
  implementing existing `TransitionOutbox`; **not** a second Queue.
  **All unacknowledged transitions, including historical wakeups, remain
  durable after terminal Run completion** until their projector verifies
  consumption and explicitly calls `AckTransition`. This matches the
  existing Memory/PostgreSQL outbox contract. Each immutable payload
  has a SHA-256 integrity fingerprint, and nonterminal projections
  must declare an actual Wakeup. Invalid projections retain a durable
  *delivery-only* quarantine diagnosis rather than blocking healthy
  work; `ListQuarantinedTransitions` inspects these records.
- `runtime_run_relations` — Stage 5 immutable child-owner registry with
  a unique Child Run ID and a unique `(parent_run_id, kind, owner_node_id)`.
  Repeated identical `Put` returns the original creation timestamp; a
  competing identity returns `runrelation.ErrConflict`. Relations do not
  require an existing Kernel Run row, matching the existing Memory/PG
  Store contract. Queries are deterministic. They do **not** encode
  parent handoff watermarks or a reconciliation scheduler.
- `runtime_commit_proofs` — revision-keyed fingerprints of committed
  Kernel state transitions; **not** a model/tool physical-effect
  deduplication protocol or a durable Run ID recovery API. An opt-in
  `Runtime.ApplyIdentified` instead places a caller-stable operation marker
  in the **existing `runtime_events` journal**, atomically with its Run CAS.
  `VerifyIdentifiedApply` can verify that exact old operation after later
  revisions or Store reopen; loss of the journal is an UNKNOWN outcome, never
  an authorization to repeat external effects. This does **not** change the
  historical unreleased SQLite v1 DDL; the current Issue #107
candidate has since hard-cut to Schema v3. See the [S2-G6 audit](../../docs/audits/2026-10-16-stage2-g6-identified-apply-evidence.md).

All Run/Create/Apply changes to these four tables use a **single short
SQLite transaction**. The adapter uses `WAL`, `foreign_keys=ON`,
`synchronous=FULL`, a bounded 500 ms `busy_timeout`, a single open DB
connection and `_txlock=immediate` for Store transactions.

**File safety.** Use a profile in an account-controlled location. On Unix-like
systems the direct parent is a private `0700` directory and the database and
its WAL/SHM are regular private `0600` files. On Windows the directory and
these files must have a trusted owner and a DACL that limits grants to the
effective user, LocalSystem and local Administrators. Owner-relative rules
are accepted for the trusted owner. The directory must pass private access
to new files so future WAL/SHM files inherit it. The adapter rejects
unrecognized ACE types, reparse points and orphan destination WAL/SHM.
The host provisions the directory and owns encryption and OS-protected secrets.

`CreateNew` initializes a uniquely named private temporary database,
closes/checkpoints it, then publishes the completed main file via a
**no-overwrite hard link** in the same directory. A failed or cancelled
initialization cannot publish a version-0 database at the requested
path. Hard-link support is required for this desktop prototype.
On Windows the adapter flushes the parent using a writable directory handle
after linking. A flush error reports uncertain publication.
Unexpected process termination during initialization may leave private
`.init-*` staging files; these are not published databases and do not
block a subsequent explicit CreateNew. Do not delete unknown files
indiscriminately. If publication is uncertain, keep the original file and
use `OpenExisting` to recover it.

Persisted timestamps used for ready/lease/due operations and relation
creation must fit signed nanoseconds (~1677–2262); invalid/overflowing
times are rejected instead
of turning a far-future task into an immediately due negative timestamp.

## Verification

```shell
cd go/agent-runtime-sqlite
go test -count=1 -race ./...
go test -count=3 -race ./... -run '^TestSQLiteRunRelation'
go test -count=1 ./... -run TestAgentCrashAndResumeInNewProcess -v
# Run outside the monorepo workspace to verify published Core-module sums:
GOWORK=off GOFLAGS=-mod=readonly go test -count=1 ./...
```

## Native Profile layout

Schema v17 keeps one original operation per `runtime_effects` record. Pending
operations retain their original input and authorization. The original outcome
remains available after consumption. The Run frontier, Effect transition,
usage in `agent_runtime_budgets`, immutable state history, and outbox commit
under the same SQLite transaction. The Store validates its full schema before
changing the journal mode of an existing file.

The hot Run record references an immutable history generation and prefix in
`runtime_state_history`. Read logical State through the Store to obtain the
complete byte-preserving transcript and the frozen pending Model request.

The Agent owns Start, Resume, Approval and Cancel. Configure an original
provider verifier when an external Tool supports outcome reconciliation.
Unknown sends stay pending until the original result or verifiable no-send
evidence is available. Retain early Tool result signals for retry when the
Runtime returns `ErrToolSignalNotReady`.

Use a new v17 file for this cohort. Early v15 and v16 drafts used the same SQL layout
with different Run state and operation evidence. `OpenExisting` rejects past
versions, extra schema objects and the retired Host budget layout before
changing database contents. Keep the previous writer and its Profile available
for reconciliation or export.

See [ADR 0020](../../docs/adr/0020-agent-centric-runtime-hard-cut.md) for the
durable execution contract and local acceptance requirements.
