# GAR-22 local execution cutover handoff

## 2026-11-29 Windows continuation

PR #164 remains a draft. The execution source measured here is
`4e573c2e0661b5abbaf32be5cc62295f07dbce6c`. The subsequent documentation
commit also normalizes the Plugin import block. The records below
"Historical checkpoint details" describe previous worktrees.

### Production boundary

- Root and local Named/Child Runs enter the same Agent loop. The Run Store
  commits effect admission, original results, consumption, usage and journal
  advances. Harness retains selection, authorization, commands and product
  projection. A remote adapter supplies its own protocol evidence.
- Removed whole-Run callback grants, transfer, retirement and custody, the
  second Model lease, executable middleware and Harness execution elections.
  An unacknowledged admission remains uncertain. An acknowledged Tool admission
  with original no-send evidence can close the physical attempt and requeue
  the logical call.
- Model and Summary consumption authenticate the recorded Effect against
  the frozen request. The Model effect receipt carries the response and its
  lossless evidence. Run State retains the logical invocation and transcript
  projection. Tool input and result preserve original opaque JSON. External
  Tool withdrawal leaves an Effect reference in the Run and zero charged
  Tool calls in the original ledger entry.
- Native SQLite v15 and Harness SQLite v5 require fresh profiles. PostgreSQL
  refuses retired layouts and incomplete Run history before initialization.
  Use the same source cohort for all writers and retain the old profiles for
  reconciliation and export.

### Measured size

The fixed Git tree scope counts production Go under `go/`, excluding
`*_test.go`, `examples/` and `conformance/`. Blank lines and comments count.

| Source | Runtime | Harness | Core total | All production Go |
| --- | ---: | ---: | ---: | ---: |
| `7c7e498d3f6e0c29edec2c0be523ea5ba23d8214` | 36,774 | 22,456 | 59,230 | 102,581 |
| `4e573c2e0661b5abbaf32be5cc62295f07dbce6c` | 26,841 | 14,327 | 41,168 | 79,323 |
| Documentation and formatting checkpoint | 26,842 | 14,327 | 41,169 | 79,324 |

The current checkpoint meets the 41,461-line limit with 18,061 fewer core
lines (30.49 percent). All production Go declined by 23,257 lines
(22.67 percent). Harness Store fell from 29 to 27 direct methods. Kernel
consolidates native writes, receipts and lease operations in its mandatory
Store, which has 13 direct methods plus the journal and outbox contracts.
Six Run statuses and three Effect phases remain.

| Commit | Production Go additions / deletions | Tests and conformance additions / deletions |
| --- | ---: | ---: |
| `a61e2128` | +104 / −160 | +81 / −10 |
| `e68af603` | +759 / −5,891 | +129 / −49 |
| `891af062` | +269 / −2,259 | +0 / −236 |
| `ec99c301` | +59 / −190 | +63 / −116 |
| `7016e1d5` | +173 / −206 | +69 / −0 |
| `8690d11a` | +1 / −1 | +99 / −1,544 |
| `4230c771` | +7 / −6 | +66 / −28 |
| `1ffdb761` | +20 / −24 | +190 / −190 |
| `5211b5e8` | +0 / −0 | +111 / −0 |
| `3e3d8052` | +0 / −0 | +349 / −773 |
| `f560d909` | +3 / −3 | +202 / −167 |
| `fe97bb28` | +53 / −99 | +134 / −137 |
| `2af2d0c1` | +0 / −0 | +107 / −133 |
| `4e5e2119` | +19 / −43 | +296 / −253 |
| `4e573c2e` | +143 / −32 | +43 / −4 |
| Documentation and formatting checkpoint | +1 / −0 | +0 / −0 |

### Local evidence

- Formatting passed for every workspace Go module with
  `node scripts/go-workspace.mjs fmt-check`. The 53 production packages and
  examples built with `go build -mod=readonly` after omitting the legacy
  conformance fixture packages.
- Kernel, state history, continuation, Handoff, budget, Context, A2A, MCP and
  HTTP packages passed race checks. The independent OTel module passed
  `GOWORK=off go test -mod=readonly -race -count=1 ./...`.
  ACP passed ordinary package tests in WSL. Its WSL race run requires a C
  compiler that was unavailable in this environment.
- `go test -mod=readonly -race -count=1 ./go/agent-runtime/native_effect_cutover_test.go`
  passed against Memory, native SQLite close/reopen and PostgreSQL 16.15. It
  exercised before-write and lost-ACK cuts, an unavailable original receipt,
  late results, child/cancellation barriers, Tool no-send requeue, byte-exact
  arguments and results, and no-effect exhaustion. The companion Hosted
  fixture reused the existing identified and anonymous rejection assertions
  across the three engines with independent Memory product persistence.
- The 21-file Harness race group passed Session, Named Agent, Summary,
  approvals, input, budget and external withdrawal checks. The SQLite
  subprocess fixture passed two approvals with both approve and reject
  decisions. The SQLite v15, Harness v5 and GORM/real PostgreSQL profile
  rejection tests passed and retained the old data.
- The standalone continuation fixture group passed with real PostgreSQL
  16.15 and Redis 8.10.1. It covered scheduler restart, terminal quarantine,
  external signal recovery and stale delivery. The A2A group covered Named
  Agent projection and competing resume/cancel on separate PostgreSQL and
  native SQLite connections.
- Gaoge-Agent-Server `512d3bf3b71c18bcd83052257dcd1da7d6dcc8b8` passed
  `go test -mod=readonly -race -count=1 ./internal/runtimehost/...` with
  a temporary modfile pointing at the exact Runtime source above. Its detached
  Host fixture changed six lines and removed two to use `OpenAgentSession`
  with a 32,768-token context and 1,024-token output limit. The original
  consumer tests covered HTTP, tenant isolation, and PostgreSQL subprocess
  crashes after the external effect and after completion before projection.
  That downstream branch implements the text slice. SDK fixtures cover
  Tools, approval and budgets.
- Go vulnerability scans of the production Runtime and Harness packages
  reported zero findings. TypeScript lint, type check, build and 48 tests
  passed. The 40-case deterministic task-agent suite passed on this source
  in 14.345 seconds without race instrumentation. Its race run timed out
  at 115 seconds.

### Long-history measurement

[The fixture](../../benchmarks/long_history_postgres_test.go) ran serially on
the same PostgreSQL 16 instance. Each test creates its own schema, checkpoints
before the Run and reports the change in WAL insert position. The baseline
and checkpoint returned the same expected answer and performed one Model call
per step.

| Steps | Baseline WAL bytes | Checkpoint WAL bytes | Reduction | Run revision before / after |
| ---: | ---: | ---: | ---: | ---: |
| 100 | 9,488,192 | 1,963,536 | 79.31% | 501 / 401 |
| 200 | 35,112,728 | 4,442,384 | 87.35% | 1,001 / 801 |

Baseline was `7c7e498d3f6e0c29edec2c0be523ea5ba23d8214`. The measured source
was `4e573c2e0661b5abbaf32be5cc62295f07dbce6c`. Run the same fixture from each
checkout with `GAR22_NATIVE_POSTGRES_DSN` set to the disposable local
PostgreSQL instance and
`go test -mod=readonly <fixture-path> -run '^TestLongHistoryPostgresWrites$' -v -count=1 -timeout=9m`.

### Remaining acceptance

Ordinary whole-package Agent, Harness and backend tests still depend on
historical conformance fixtures for the retired Grant, Callback and Managed
contracts. The standalone continuation module reproduces this at compile time
with `GOWORK=off go test -mod=readonly ./... -run '^$' -count=1`. The error
begins in the Core conformance package with `ChildExecutionGrant`,
`OwnedPhysicalRecovery` and `ManagedSafePoint`.

Migrate those remaining assertions to native Effect and Run transitions,
then run the full fixed-SHA static, race, coverage, security and integration
targets. Independent review still requires a separate reviewer. GitHub CI
remains disabled, and the PR remains open and unmerged.

## Historical checkpoint details

### Previous continuation checkpoint from the original environment

**R1 remains incomplete. This is an actively changing, uncommitted hard-cut
worktree, not an integrated candidate. Do not restore the removed architecture
to satisfy old tests.** HEAD is still `61b09bede23599c868c27309925f4807e8c43567`.
Only this handoff and ADR 0020 were read as handoff material in this continuation;
no candidate/archive, agent, Qual, main/downstream worktree, commit/push/CI or
production database operations were used.

### Production changes actually applied this continuation

- Deleted Kernel whole-Agent callback `ChildExecutionGrant`, physical
  admission/entry, callback-return, retirement/closure, custody and Managed
  authority/Host binding/transfer/safe-point/`managed_resume` implementation.
  The mandatory Store no longer exposes those ports. No replacement callback
  Grant, completion receipt or retirement table was introduced.
- Added native `Effect` pending/recorded/consumed facts for actual model,
  summary and Tool operations in the existing Effect storage and Commit
  transaction. The Run has its current operation `Frontier`. Agent's normal
  mutation reducer admits actual dispatch, records original outcomes and
  consumes them with state and existing native usage proposals. A Run lease
  now protects computation only, not a persisted whole-callback lifetime.
- Memory, GORM PostgreSQL and native SQLite production compile against this
  contract. Callback Effect/owner/Managed maps and SQL writers/models were
  removed. Native SQLite is a fresh schema v15, rejecting older profiles before
  changing journal mode. PostgreSQL migration refuses old Managed/owner tables
  and old Effect/Run shapes before AutoMigrate; no historical data is rewritten.
- Original model recovery no longer needs a callback-return receipt. It uses
  the original physical sampling plan, provider binding, original verifier or
  native reservation, including the existing rejected/hosted receipt reducer.
  Tool recovery likewise uses original operation input, native reservation and
  exact original Tool verifier. Unmetered terminal Tools now stage the actual
  Tool outcome as metered Tools do, before business consumption.
- Native `Runtime.Cancel` forwards through native immutable child Run links;
  every backend terminal commit rejects pending effects and nonterminal child
  Runs in its transaction. Unknown effects cannot be settled by callback death
  or lease expiry. Lost admission ACK never becomes permission to send by
  merely reading an identical target; only result/consumption ACKs are observed.
- Native Agent mutations now carry an exact transient first-party source/target
  seal (including the entire mutation and original ledger proposal). A public
  computation lease alone cannot rewrite the Agent frontier or forge an Effect
  outcome. Original model/Tool recording is receipt-only: expiry/takeover of the
  computation lease cannot discard a genuine original return. No such seal is
  persisted as another callback lifecycle.
- Removed Harness Managed Host binding/recovery branch/authority initialization
  and its first-party Context/Summary/Budget storage ports. Approval decisions
  retain their checkpoint identity and native journal, not callback Grant
  correlation. Handoff's local control binding now delegates safety to native
  Run/effect transactions instead of removed callback custody.

### Verified checkpoint, not acceptance

- Passed production build:
  `go build ./go/agent-runtime/kernel ./go/agent-runtime/memory ./go/agent-runtime/agent ./go/agent-runtime-postgres ./go/agent-runtime-sqlite ./go/agent-runtime/handoff`.
- Passed new narrow behavior check, finally with `-race`:
  `GAR22_NATIVE_POSTGRES_DSN=<isolated-test-URL> go test ./go/agent-runtime/native_effect_cutover_test.go -race -v -count=1 -timeout=90s`.
  Memory, actual native SQLite (including real close/reopen), and isolated real
  PostgreSQL exercise model completion/consumption, unknown post-admission
  failure, no redispatch, original verifier recovery, raw terminal Tool receipts,
  lease-only forgery refusal, admission-before-write/admission-lost-ACK,
  original-record-before-write/record-lost-ACK/consume-lost-ACK, cancellation
  racing the original provider, and native child subtree cancellation. A
  separate Memory-clock test proves the original result is recorded after
  computation-lease expiry and a new native owner consumes it without replay.
  Generic local cancellation of a pending remote shadow is refused, not
  substituted for a protocol ACK. Native deadline control has the same
  fail-closed guard; that deadline branch was built but not separately tested.
  This is an explicit-file check because old conformance tests still reference
  deleted types. It is **not** a normal package-suite pass.
- Passed `git diff --check`; changed Go files were gofmt'd before counting.
- Final race evidence:
  `/private/var/folders/48/zztpgbn53cbd49flfgchs18h0000gn/T/opencode/gar22-native-effects-race.log`.
  PostgreSQL used only the user-designated Docker test instance on
  `127.0.0.1:55432`, database/user `agent_runtime`, with new per-test schemas
  removed by the tests; the container remains running. No other database was
  used. The full Tool/approval/summary/input/budget fault matrix and schema
  refusal behavior tests have **not** been qualified. Previous-session evidence
  below does not qualify this changed execution contract.
- Harness/edge build is currently broken on remaining old cancellation and
  dispatch consumers, including `RootDeferredCleanupEligibility`,
  `ReconcileRootDeferredChildren`, `LookupChildExecution` and custody lookups.
  Those are real residual authority consumers, not reasons to re-add facades.
  Existing behavior tests/conformance sources are retained but need migration
  to original operation transaction faults; they currently do not compile.
  The last actual consumer build failure is preserved in
  `gar22-native-consumers-build.log` in the same evidence directory.

### Fixed accounting at this checkpoint

Same fixed scope: actual tracked plus added production `.go`, excluding
`*_test.go`, `conformance/`, `examples/`, and absent deleted files; no production
relocation. Newly added test file is not credited as production savings.

| Scope | Files | LOC | Change from prior session's handoff |
| --- | ---: | ---: | ---: |
| Runtime | 146 | 28,513 | -5,306 |
| Harness | 79 | 19,148 | -588 |
| Core | 225 | **47,661** | **-5,894** |
| Whole Go production | 396 | **86,627** | **-8,343** |

Core is still **6,200 over** the unchanged 41,461 gate. From original baseline
59,230, net reduction is 11,569. Whole-Go reduction from 102,581 is 15,954.
Relative to this HEAD, production source is +1,297/-10,590 (net -9,293);
tests/contracts are +1,879/-1,489 (net +390). Both include untracked additions;
test changes are not production savings. Documentation is this handoff only;
its final length is recorded in the final command output. These counts must be
rechecked after further implementation.

### Immediate work, within the same R1

1. Harden the native Effect reducer with actual original no-send/retry evidence,
   child/deferred result frontiers and original receipt/usage fault tests. Do not
   infer completion from status or a new observer's composition. Extend the
   narrow SQLite reopen/PostgreSQL checks before claiming the backend contract.
   In particular, **acknowledged Tool no-entry and subsequent requeue are not
   complete**: no-send must settle from its original evidence, not a matching
   target after a failed admission ACK; a consumed stable ID currently refuses
   redispatch. Some old no-send/retry paths therefore fail closed/retain pending
   obligations instead of completing recovery. Do not call this preserved
   functionality or solve it by accepting a fabricated transcript receipt.
2. Finish eliminating Harness cancellation/dispatch/Interaction/retry/budget
   execution authority and update all production consumers; do not introduce
   compatibility methods for removed callback APIs. Remote Start and opaque
   interactions still need their actual native Effect contracts.
3. Migrate necessary existing behavior assertions to native transactions,
   preserve context/summary/input/approval obligations, compile all consumers,
   then recount the fixed gate. No full R1 or acceptance claim yet.

The remainder of this file is the **previous session's historical checkpoint**,
not the present contract or present verification status.

## Status and limits

**R1 is NOT complete or release-qualified.** This work removes the independent
Canceller composition and the duplicate Harness cancellation Effect lifecycle.
It does not complete the requested first-party execution responsibility handoff.
The remaining architecture is listed explicitly below; passing focused checks
must not be interpreted as passing GAR-22 or the ADR reduction gate.

- Workspace: `/Users/mini/Coding/GAR-agent-centric`.
- Branch: `refactor/agent-centric-runtime`.
- Base/unchanged HEAD: `61b09bede23599c868c27309925f4807e8c43567`.
- All implementation changes are uncommitted in this workspace.
- No agents, Qual operations, commits, push, merge, CI changes, downstream
  workspace changes or production database/permission operations were performed.
- Read the candidate diff and both candidate audit notes. Selectively reused its
  interface-removal and native fault-test migration ideas, not its qualification.
  Did not modify the candidate or archives.

## Actual responsibility handoff

| Responsibility | Actual owner after this change | Preserved original facts | Still blocking complete R1 |
| --- | --- | --- | --- |
| Root/named/local child Start/Resume | Existing native Agent/Kernel transactions | Frozen selection, Run identity, parent binding, original model/tool state | Whole-callback Grant/return/retirement remains |
| First-party Cancel entry | Owning `kernel.Runtime.Cancel`, no injectable Harness canceller | Original Run identity and native control Commit result | Harness still selects/traverses cancellation scope |
| A2A/ACP cancellation dispatch | Original protocol adapter and its durable revision CAS | Task/session binding, admitted request, callback return and original protocol receipt | Remote Start still has a Harness dispatch lane |
| Remote cancellation recovery | Original protocol observation | Unknown admitted request stays unknown; local terminal is not a remote ACK | Not yet one common native Effect representation for all operation kinds |
| Session/Turn/Invocation/Item | Harness product projections and frozen choices | Actor, request, selection and transcript history | Interaction and cancellation product authority remains elsewhere |
| Approval/Allowance/Retry/Usage | Existing native controls/budget transactions plus residual Harness guards | Original checkpoint, hard limits, reservations and receipts | Independent Harness retry authorization and control fences remain |
| Managed recovery | **Unchanged existing Managed implementation** | Existing context, summary, input, approval and budget obligations | Host binding, authority, transfer and dedicated recovery ports remain |

There were already no production `AgentStarter` or `agentResumer` definitions at
this starting HEAD. Their absence is not attributed to this work.

## Deleted entry points, state and public surfaces

Production files removed:

- `go/agent-runtime-harness/cancellation_effect.go`
- `go/agent-runtime-harness/native_cancellation.go`
- `go/agent-runtime-harness-postgres/cancellation_effect.go`

Removed `Dependencies.Cancellation`, `Runner.cancellation`, `RuntimeCanceller`,
`LocalKernelCanceller`, `LocalKernelRunKindCanceller`,
`RemoteDelegationCanceller`, `RuntimeCancellationReconciler`,
`CancellationEffect`, its outcomes/context accessor, and the separate
claim/receipt/projection validators and writers. Removed obsolete
`Plugin.OwnsRemoteDelegation` ports from A2A and ACP; the actual native protocol
observer and public protocol controls remain.

The deleted Harness Effect lifecycle no longer elects cancellation through
`harness.cancel.effect`, `hcanceleffect_*` or `hcanceleffectdone_*` Items.
Memory rejects those reserved namespaces. PostgreSQL/GORM SQLite `New` and
`Migrate` refuse old profiles containing these facts, including orphan IDs,
without changing the old rows. This is not a history migration or dual write.
No replacement table, receipt/proof type, compatibility facade or coordinator
was added. The Harness SQLite adapter reuses the same Harness store contract.

Native protocol cancellation no longer checks or writes a second Harness
physical claim or receipt. Already-admitted A2A cancellation uses `LoadRun` to
observe its original Task; it cannot issue another `CancelTask`. ACP retains
its own admitted notification and original Prompt-return rules.

## Native transactions actually exercised

The change **reuses**, rather than invents, existing native protocol
`Runtime.Apply`/`Store.Commit` and first-party `Runtime.Cancel` transactions.
It does not yet consolidate all Model/Tool/Summary/Interaction lifecycles into
one native Effect transaction.

The migrated remote matrix distinguishes:

1. Admission fails before Commit: no original protocol request was admitted;
   a fresh native CAS may admit exactly one physical request.
2. Admission commits but its ACK is lost: zero physical callbacks may have run,
   but the original request is durably admitted. Recovery cannot resend it or
   infer no effect. It remains unknown without original authoritative evidence.
3. Physical callback returns but its return fact is not committed: retain the
   unknown obligation; do not fabricate a return from a local terminal Run.
4. Original return commits, with lost ACK: recover from the same persisted
   original operation and protocol receipt, without another physical callback.
5. Terminal protocol receipt commits, with lost ACK: project the exact original
   receipt idempotently, without Host election.

The former candidate's Host `intent-ack-loss`/`effect-before` recovery lane is
removed, not broadened with another Host recovery predicate. Faults are now
injected into actual native protocol admission/return/receipt commits.

## Behavior-test migration

- Custom local Canceller failures migrated to original native Store Commit
  before-write/lost-ACK faults, with reconstructed controller and no child restart.
- Same-ID foreign Kernel tests assert actual owning root/child cancellation and
  that the foreign Kernel remains unchanged. Existing foreign-owner composition
  rejection and running-model cancellation protection remain.
- Remote custom-Host fixtures migrated to the existing `RemoteShadowObserver`
  contract with native durable admission and signed original receipts.
- Kept native no-Run/creation-decision, waiting capacity, frozen pre-Invocation,
  historical child/retry, immutable history and legacy quarantine assertions in
  `cancellation_lifecycle_test.go`.
- Added native protocol admission-vs-terminal races, callback-return-vs-terminal
  races, foreign protocol owner/snapshot rejection, public retired-namespace
  forgery rejection and real SQLite close/reopen recovery.
- Real A2A/ACP adapter tests remain; deterministic Store fault fixtures do not
  replace their protocol-specific receipt semantics.
- The broader Harness control check initially found a real regression: a
  completed product-only historical child elected an unnecessary Host fence.
  Reused its existing original no-Run/no-dispatch evidence rather than granting
  execution from product status. The assertion was not changed. Both its exact
  regression test and the affected-control group subsequently passed.

## Verification and evidence

Local evidence directory:
`/private/var/folders/48/zztpgbn53cbd49flfgchs18h0000gn/T/opencode/`.

Passing focused checks:

| Check | Evidence |
| --- | --- |
| Native remote protocol matrix: Memory, GORM SQLite, native SQLite | `gar22-remote-native.log` |
| Native creation/no-dispatch/history/retry lifecycle matrix | `gar22-native-lifecycle.log` |
| Native SQLite real close/reopen and original callback race | `gar22-remote-reopen-race.log` |
| Remote native matrix with `-race` | `gar22-remote-race.log` |
| Real PostgreSQL native protocol/control Commit matrix | `gar22-real-postgres-url.log` |
| Real PostgreSQL unknown effects/admission/return races with `-race` | `gar22-real-postgres-race.log` |
| Real PostgreSQL cross-connection pre-control failure; standard/pending A2A Session cancellation | `gar22-a2a-preflight-url.log` |
| Retired Profile refusal with unchanged original rows, SQLite and real PostgreSQL | `gar22-profile-sqlite.log`, `gar22-profile-postgres.log` |
| Harness affected controls/context/allowance/hosted receipt/retry tests | `gar22-harness-controls-final.log` |

The affected Harness command was:

```sh
go test ./go/agent-runtime-harness \
  -run 'Test.*(Cancel|Cancellation|Allowance|RootRetry|Hosted.*Receipt|ContextSummary|RunInput)' \
  -count=1 -timeout=90s
```

Also passed: affected module builds (Runtime, Harness, both Harness stores, A2A,
ACP, HTTP, MCP), the Harness/A2A/ACP public Go consumer contracts, targeted real
A2A/ACP cancellation tests, Harness native Commit/running callback tests with
`-race`, Harness SQLite no-entry/native cancellation checks, and `git diff --check`.

PostgreSQL was a newly initialized **isolated PostgreSQL 16.16 cluster**, private
Unix socket `pg.TDOgPI`, port 55432, no TCP listener. Tests used isolated schemas.
The cluster was stopped after testing; its diagnostic files remain in the
approved temporary directory. No existing service/database was used. An initial
keyword-DSN invocation was rejected by the test fixture before connecting; the
URL-DSN rerun above is the actual passing PostgreSQL evidence.

Not run: complete repository suites, full consumer cohort/downstream acceptance,
full GAR-23/24 acceptance, Redis integration, Windows or independent review.
No claim of completion for untested remaining Managed/native authority cuts.

## Fixed production accounting

Count tracked production `.go`, excluding `*_test.go`, `conformance/` and
`examples/`; deleted files excluded, no code relocation. Added test files and
this document are counted separately, never credited as production reduction.

| Scope | Current files | Current LOC | Delta from this HEAD |
| --- | ---: | ---: | ---: |
| Runtime | 167 | 33,819 | +4 |
| Harness | 82 | 19,736 | -809 |
| Runtime + Harness | 249 | **53,555** | **-805** |
| All Go production | 432 | **94,970** | **-950** |

- Original core baseline 59,230: cumulative reduction **5,675**.
- R1 start 55,711: cumulative reduction **2,156**.
- Required final gate 41,461: still **12,094 over** the gate.
- Original all-Go baseline 102,581: cumulative reduction **7,611**.
- This change: core production **+141/-946**, all-Go production **+156/-1,106**.
- Tests/contracts **+1,411/-1,489, net -78**, including untracked additions and
  the real preflight-test rename as delete/add. These are not production savings.
- Documentation: this progress report only; final line count is in stdout.
- No dependency version change; incidental Go workspace checksum churn restored.

## Remaining handoff / next implementation dependency

The structural blocker to deleting the rest safely is concrete: the existing
Agent/Kernel still treats the **whole Agent callback** as a physical Effect.
An interrupted callback therefore needs Grant/return/retirement custody, and
Managed adds another source/transfer/Host authority lifecycle around it. The
native model/tool receipts already contain physical facts, but are not yet the
sole native authority used for all cancellation/recovery decisions.

Next implement within this same R1 scope, not another compatibility layer:

1. Make persisted Run and actual physical operation facts the only frontier;
   remove whole-callback physical custody while preserving unknown model/tool,
   approval, input, context/summary and quota obligations atomically.
2. Remove Managed end to end across Agent, Kernel, Memory, PostgreSQL, SQLite,
   Harness binding/public ports and fresh-profile schemas. Do not just delete
   safe-point checks while leaving interrupted obligations unverifiable.
3. Move parent/subtree cancellation and all first-party continuation into those
   native transactions. Delete the remaining Harness `cancellation*.go`,
   `external_tool_control.go`, cancellation branches in runner/Invocation/Subtask,
   and product-store execution guards rather than copying them into a coordinator.
4. Put real external Interaction/opaque effects under their original native
   operation contract. Product CAS must not authorize callbacks or continuations.
   Finish native retry/allowance/approval/budget ownership and remote Start.
5. Recount the fixed gate and qualify one integrated candidate. This working
   tree is **not** that candidate and must not be recorded as complete GAR-22/R1.
