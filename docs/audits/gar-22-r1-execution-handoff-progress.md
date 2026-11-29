# GAR-22/R1 execution handoff — incomplete working tree

Date: 2026-11-29. Implementation collaborator, not independent acceptance.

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
