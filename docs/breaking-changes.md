# Breaking changes (pre-stable Beta)

## AC-08 R1: native execution and external effects

- The native Runtime owns first-party admission, approval, terminal projection
  evidence, and retry accounting. Harness dispatch accepts only a frozen
  external Handoff Start and its original rejected-before-send or returned
  receipt. Root and native child dispatch grants and Host approval settlement
  are retired. Product Invocation/Turn terminal projection requires the
  original Runtime observation or an exact original external effect result.
- The only SQL budget ledger is `agent_runtime_budgets`, owned by Kernel
  transactions. Earlier profiles used `agent_harness_budgets` for the
  shared table; both initializers now reject that retired table without
  rewriting it. Resolve or retain the original obligations using the
  stopped previous writer, then initialize a fresh profile. No parallel
  ledger, dual write, or migration of live data is provided.

## Agent-centric first-party execution (AC-01)

- Replace `harness.NewToolTimelineMiddleware` with `harness.NewBoundedToolTimelineAdapter`.
  The old Tool execution wrapper and its duplicate timeline projection are removed.
- Configure Context Summary through `ContextSummary`, with explicit matching
  `BoundedContext` and `BoundedBudget` for budgeted operation, not a
  `RunMiddleware` registration of its Context owner. The Runner selects
  the original concrete Context stage directly.
- Configure `BoundedContextAdapter` exclusively through `Dependencies.BoundedContext`
  (or the matching Summary owner). Its executable `Run` middleware interface and
  registration name are removed; a competing Run wrapper or request preparer is rejected.
- Removed `NewContextRunMiddleware`, `HydrateContextRun`, `NewManagedContextPreparer`,
  and the public `BoundedContextAdapter.Prepare` / `PrepareRequest` methods. The
  single `NewBoundedContextAdapter` supplies hydration and preparation to the Runner;
  no separate Host lifecycle or standalone compaction entry remains.
- Configure Budget exclusively through `Dependencies.BoundedBudget`; partial and
  triple middleware registrations no longer compile (`BoundedBudgetAdapter.Name`
  is removed). One owner encloses the fixed Run/Model/Tool stages.
- Removed public Run/Model/Tool middleware, Next and chain registration APIs.
  Use explicit first-party stages, request preparation, model/Tool ports and
  observers instead. Standalone Budget execution and public Model response
  authority registration are removed. Use `harness.NewModelTimelineObserver`
  for best-effort live events. The Harness snapshot synchronization projects
  committed Model receipt facts idempotently, including on Refresh after restart.

- Removed `agent.Dependencies.ManagedRecovery` and `AgentSessionContextOptions.ManagedRecovery`. Recovery capability is derived from the exact registered Host Store and first-party stage sources; the persisted original capability cannot be changed on reopen.

- Root execution custody observations now use the single `kernel.ExecutionCustodyStore.VerifyExecutionCustody` port and shared `VerifyExecutionCustodyFacts` reducer. The five prior settlement verification methods and their separate Store interfaces are removed. The explicit read predicate does not grant dispatch or control authority; the later write must still arbitrate the original transaction.

- Child and Root physical callback returns now use `RecordPhysicalCallbackReturn`, `LookupPhysicalCallbackReturn` and the common `PhysicalCallbackCompletion` fact. The separate `MarkChildExecutionSettled` command and Memory settled-revision field are removed. Child consumption validates the original complete return snapshot; new SQL writes use the same callback-return columns. Old SQL settled-revision-only rows fail closed pending the AC-03 schema cut; a legacy revision marker cannot fabricate a return receipt.

- Physical execution admission now uses one `kernel.PhysicalExecutionStore` and `BeginPhysicalExecution` transaction with `PhysicalAdmission`. The old Child/Owned Store interfaces and admission methods are removed. Runtime binds the original committed result directly through `AdmitPhysicalExecution`; `WithPhysicalGrant` and standalone unleased Root admission are removed. Parent-bound operations still fence immutable physical ancestors; independently leased operations retain native lease/epoch and attempt-specific commit acknowledgement, and managed continuation consumes the original predecessor in that same admission transaction. A visible Grant cannot be converted into a new admission permit.

- Physical retirement observation is part of `PhysicalExecutionStore`; the separate `OwnedRetirementStore` capability is removed. Managed retirement keeps a single source ID and closure digest in the receipt, not a nested copy of the complete Managed Transfer and terminal snapshot. SQL current Managed rows now index the sole history payload (legacy NOT NULL payload columns contain JSON null on new writes); the original history must resolve before a retirement can be observed. Empty ordinary retirement receipt wire remains unchanged; old nonempty managed closure objects are not interpreted as the new reference format. Schema and explicit legacy cutover remain AC-03 work.

- Managed cancellation is now an ordinary `ApplyControl` transaction carrying the original authorized recovery selection through its `CancellationGuard`. Removed the standalone `CommitManagedCancellation` Runtime/Store API, `ManagedCancelRequest` and separate managed budget cancellation reducer. The Store qualifies the exact expired predecessor and descendant/ledger facts, consumes its Effect, commits the common native cancellation, revokes the owner and records the actual resulting selection in the same transaction. Exact ACK replay returns the committed snapshot; no second terminal snapshot is constructed before commit.

- The Kernel Store now exposes one Run write transaction, `Commit(ctx, runID, revision, mutation, authority)`. Removed Store `Apply`, `ApplyExecution`, `ApplyControl`, `ApplyOwnedPhysicalRecovery` and `ControlStore`; existing Runtime feature methods submit that same command. Original lease, control or receipt proof are transient mutually exclusive authority inputs (zero is an unclaimed/ancestor-fenced write), not selectable execution modes. The same native transaction qualifies source, commits Run/accounting/journal and returns the actual committed snapshot and owner-revocation result. Store implementations and fault fixtures must use the new method; no fallback write port is retained.

- Agent physical return recovery now exposes only `Runner.ReconcilePhysicalExecution(ctx, runID)`, replacing `ReconcileChildPhysicalGrant` and `ReconcileRootPhysicalExecution`. The persisted Run parent relation selects the original ownership constraint; an unreturned callback remains fenced. Original Tool ledger outcomes always require their original opaque evidence.

## Mandatory Kernel Store contract (AC-08)

All native execution, custody, physical admission/retirement, quarantine, and
managed-recovery operations are mandatory methods on `kernel.Store`.
The former `ExecutionStore`, `PhysicalExecutionStore`,
`ExecutionCustodyStore`, `ExecutionQuarantineStore` and
`ManagedRecoveryStore` interfaces and corresponding Runtime capability
queries are removed. Custom Stores implement the complete contract; wrappers
and fault fixtures may embed it and override individual methods. No optional
port selection or legacy execution fallback remains. Existing transactional
qualification, lease, receipt, and control invariants are unchanged. This
interface cut requires no additional SQL profile change.

## Native SQL Profile hard cut (AC-03)

SQLite v14 and the matching PostgreSQL layout store one permanent Effect
row and an active ancestor index. Separate Grant identity, retirement, and
replicated ancestor Grant tables and earlier SQLite migration entry points
are retired. Initialize a fresh Profile; the current adapters reject legacy
layouts without modifying their data. Resolve original obligations with the
previous writer and retain or export the original Profile before cutover.

## Agent hot state and immutable history (AC-04)

The existing Run Create/Commit transaction now stores sealed Agent history
as immutable ordered entries, selected by the current hot State envelope.
The complete logical Snapshot is reconstructed byte-for-byte before exposure
or authority verification. Pending model requests retain only their unmatched
raw bytes plus references to the exact transcript suffix of the same revision;
pending receipts stay in hot state. No logical Agent wire or SQL schema change
is required for this refinement. Do not mix writers.
The SQLite v14 and matching PostgreSQL layout require a fresh Profile;
earlier Profiles remain unchanged. Do not decode the internal state column
as logical Agent JSON or mix old/new writers.

## Native Agent budget (AC-04)

The BoundedBudget adapter must use exactly the same native Run and ledger
Store instance as Runtime. The split-store Model/Tool reservation, dispatch,
receipt, and finish paths are retired. Host scope resolution enrolls the Run
at creation; later accounting reads that binding. Projection follows the
native commit. Legacy split-store execution state is not migrated or
requalified; resolve its original obligations with the previous writer.

## Agent-as-Tool composition (AC-05)

Use `handoff.New(handoff.Config{Local: loop, Remote: remoteResolver})` for
the fixed local Agent and independent remote route. The frozen `Delegation.Remote`
bit is the only local/remote selector. Removed `NewRouted`, `NewDeferredAgent`,
`NewAgentWithRemote`, `NewDeferredAgentWithRemote`, `NewDeferredAgentWithRouting`,
the route classifier and duplicate ownership-query APIs; no aliases remain.
`PrepareLocal: true` calls the same local Agent's `PrepareRun`; the Host later
invokes that original Agent's `Resume`. Custom nonremote resolvers use `Opaque`
and cannot acquire local authority from a resolved Agent or matching Run ID.
A fixed custom `Local` must explicitly implement `LocalKernelChildRunner` to
attest Kernel ownership. Native observation uses `LocalAgent` and
`ObservesLocalDelegation`; physical control still requires the original custody
proof. Remote authorization, signed shadow receipts and protocol cancellation
remain independent. This composition change adds no persisted state.

## Unified Tool return frontier and recovery (AC-05)

The private sealed Agent state is now `agent-state-opaque-v5`. Pending Calls
retain their original identity exactly once. Waits and terminal receipts share
one CallID-bound return collection, including the original wait evidence when
available. Root and parented physical Agent admissions use one native leased
execution and retirement protocol. Receipt-only recovery consumes the original
returned callback and never opens an independent Tool execution lease. An
unresolved physical child retains its ancestor fence and must not borrow a
Root's deferred-control authority.

Removed `budget.Coordinator.DispatchTool` and `ResolveUnsentTool`; native
Agent accounting uses `PlanDispatch` and the sealed `PlanUnsentToolDispatch`
in its existing atomic Run transition. Unmetered Tool recovery is also bound
to the original Call digest and physical callback return. This is not new
approval custody, provider completion or budget authority. Complete old
obligations with the previous writer and retain its Profile; use a fresh
Profile for the new writer. No in-place migration or old-state fallback.

## Unified Agent call allowance (AC-05)

`agent.StartRequest` and `harness.StartRequest` now accept one
`CallAllowance`, with optional `Renewal *AutoAllowancePolicy`. The separate
`AutoAllowance` start and Invocation input fields are removed. Manual grants
accept call increments only; both grant paths extend the same cumulative
ceiling within the original hard Run limits. The read-only View still exposes
renewal progress. Host retry seals the single original allowance, including
its nested renewal policy, and rejects legacy separate-policy inputs.
Removing the independent admission field also changes Config admission hashes
for requests without an allowance; use only the new writer on a fresh Profile.

The single allowance record
contains the ceiling, renewal policy and progress. Older sealed states are
rejected rather than interpreting a previously automatic policy as manual.
Finish original obligations with the prior writer and retain its Profile;
use a fresh Profile for the new writer. No in-place data migration is provided.

## Owned physical callback entry and no-entry retirement

Custom `OwnedPhysicalExecutionStore` adapters must implement
`CheckOwnedPhysicalEntry` using the same native Run transaction/mutex as
the original Grant, lease, settlement and managed transfer facts. Return the
authoritative remaining lease and deadline durations; a lookup or the
caller's expiry is not permission to enter the callback.

An exact acknowledged ordinary admission that did not enter the callback
can persist `not-entered-v1` evidence and retire only that Grant. This is
not Host completion, control custody or a receipt replay authority.
Unknown admissions and unresolved managed successors remain fenced.
No new SQL schema version is needed, but old writers must not mix with
the new evidence semantics. A due Run may consume a qualified known receipt
through the existing explicitly bounded first-party RunChain, without
dispatching new Model/Tool work. Opaque Host Run middleware and branches
requiring Host inputs, completion-policy or summary callbacks fail closed.
The original shared budget's cancellation and terminal projection still apply.

The Harness-owned admission uses the reserved `owneddispatch_` Grant ID
namespace for immutable dispatch correlation (not new execution permission).
Custom ordinary ID sources must not generate that prefix. The original
no-entry ACK closes only its linked Harness dispatch; a historical
uncorrelated retirement cannot prove this relationship. New writers must
not mix with writers that do not recognize the Host no-entry boundary.
No additional SQL schema change is required.

## Original physical admission ACK

Owned physical admission no longer converts a Store error to success merely
because an equal public Grant is observed. Store adapters may use the supplied
`OwnedPhysicalAdmission.CommitOutcome(err)` only at their actual native COMMIT
boundary, and must return that result directly to permit original-invocation
ACK recovery. Definite refusals, untyped or wrapped errors, cancelled calls,
and observations from another attempt do not authorize dispatch. If a committed
Grant cannot be safely reconciled within the original live invocation, it
remains fenced; a later caller cannot invent the missing physical return.
The existing `AdmissionSourceHash` now also commits to the private attempt
for ordinary owned admissions. Existing persisted Grants are unchanged.
This change adds no schema migration beyond the permanent identity migration
described below.

## Permanent physical Grant identity (SQLite v10)

Stop old writers before initializing the new identity constraint. Existing
exact v9 SQLite files require explicit `MigrateV9ToV10` (or
`MigrateV9ToV10With` with the original encrypted connection); PostgreSQL hosts
run `postgres.Migrate` before serving the new Store. A physical Grant ID is
reserved atomically for the Store lifetime, across Owned, Borrowed and Managed
admissions. Retirement or transfer never makes it reusable. Existing retained
identities are reserved without inventing new authority; already-discarded
pre-v10 history cannot be reconstructed. Ambiguous retained identities abort
migration rather than being merged. No mixed-version writers.

## Native accounting table (SQLite v11)

Fresh Kernel stores use v11. Stop writers and back up existing v10 files, then
run `MigrateV10ToV11` (or `MigrateV10ToV11With` using the original encrypted
connection). This is a schema-only step; existing Harness ledgers are not
transferred or erased. A separate verified execution-path cutover is required
before a previously budgeted Run can use native accounting. PostgreSQL
retains its existing ledger table and runs `postgres.Migrate`.

The co-located native Model/Tool path requires the same Kernel Store as the
Budget adapter. It commits dispatch, original receipt, and terminal lifetime
accounting with the Run. Standard `OpenAgentSession` selects the native Kernel
ledger, including Managed recovery.

`Run.BudgetScopeID` and `Run.LogicalParentRunID` now freeze the original
accounting identity and logical ancestry. Custom native Stores implement
`CreateRequest.Budget` / `Record.BudgetEnrollment` as part of the original
Run creation transaction; the new Run and ledger enrollment commit together.
The original local parent chain is checked at Create, owned admission and
physical entry, with or without shared budget. Fixed, callback-scoped local
Named Agent Start/Approval consumes native identity, Grant/Lease and the
original approval journal; Host Stores reject a second Host dispatch for
that frozen child. Remote/opaque routes retain their own effect receipts.
Custom `kernel.Store` implementations must also implement
`DecideBeforeCreate(context.Context, RunCreationDecision)` and
`LoadCreationDecision` instead of the cancellation-only API. Create and either
negative decision share one immutable key and budget transaction. A negative
identity cannot create a Run or fabricate membership; Retry validates the
actual terminal or negative predecessor, including an uncreated first Attempt,
before enrolling its selected successor. Native ordinary
`Cancel`, `Expire` and terminal writes settle the original scope under the same
Store transaction. `Runtime.CancelBudgeted` is removed, without an alias.
Unknown dispatched effects still block cancellation or expiry without revoking
quota. Native receipt recovery uses the persisted binding, not a new Host scope.

The Host still selects the original Attempt and projects committed facts.
Qualified first-party Root Start/Retry, fixed scoped local Named Agent
Start/Approval, ordinary and Managed Resume, and allowance control no longer
append a Host execution-dispatch grant or receipt. The native
creation identity, Grant, Epoch, callback return and retirement are the
authority. Applied approval is read from the Kernel journal and projected
idempotently. Opaque/external callbacks retain their independent effect fence.
A configured but unused Interaction handler or BudgetAuthority does not by
itself elect Host dispatch. Qualification uses the exact Runtime, frozen
accounting obligation and actual selected ledger; contradictory evidence is
rejected. Custom compositions with actual independent effects or externally
bound execution custody retain their original fences.

For a fixed eager local Named Agent using the same native budget adapter, Host
capacity preview does not enroll the child. The original frozen delegation
selects its subtree limit and native Create atomically occupies its lifetime
capacity with the Run. A definitive native Create refusal can close the
original Handoff admission without a fabricated Run; temporary capacity
refusals retain the same frozen selection for continuation. Unknown Create
outcomes cannot be retried. Qualified fixed local eager or deferred Handoff
uses the frozen parent and child selection and native Create/negative-decision
arbitration without an additional Host dispatch election. Separately routed or opaque
callbacks retain their original admission boundary; an already existing Host
dispatch may be repaired only from its exact original return evidence, without
reinvocation. No new database schema is introduced by this Handoff cutover.

Existing split-store accounting is not transferred automatically. Reopening
a previously budgeted Turn whose Host and Kernel ledger records diverge is
rejected rather than creating a replacement history. PostgreSQL migration adds
the two Run binding columns; SQLite v11 stores them in the existing Run JSON
(no additional table or schema version). Opening a native SQLite database or
migrating PostgreSQL rejects a live local Agent registered in the native ledger
without its original matching binding, and bound Runs with missing or conflicting
membership. Historical unbound terminal Runs and registrations without a Run
are retained. No binding is inferred or written by this check. The shared
PostgreSQL table cannot distinguish active legacy external accounting from a
native registration, so those deployments also require prior reconciliation.
Drain old writers and reconcile with the previous writer before switching.
Explicitly composed external accounting retains its legacy path and cannot
certify Managed recovery. Actual deployed data must be verified separately.

## Atomic Root execution admission (pre-stable hard cut)

Automatic Root execution no longer calls `AcquireExecution` followed by a
separate Grant admission. `Runtime.AdmitOwnedPhysicalExecution` accepts the
complete original Snapshot and a single private admission proof; it returns
the committed Lease/Grant result and a Runtime bound to that pair. The old
Runtime `BeginOwnedPhysicalExecution` and
`BeginOwnedPhysicalExecutionForDispatch` entries are removed without aliases.
For custom Stores, `OwnedPhysicalExecutionStore.BeginOwnedPhysicalExecution`
now accepts one opaque `OwnedPhysicalAdmission` and returns
`OwnedPhysicalAdmissionResult`. The Store resolves the next epoch and expiry
under its authoritative lock, commits them with the Grant and permanent
identity reservation, or leaves all of them unchanged. Existing explicitly
borrowed Leases take the same admission path without changing their owner or
expiry. Generic Acquire remains for non-Root and explicitly leased operations.

Memory, SQLite and PostgreSQL use the same lease planner (signed 64-bit
epoch ceiling, millisecond-rounded positive duration). New ordinary
admission commitments bind the full Snapshot and original private attempt;
existing historical commitment fields are not rewritten. A Store reporting
a genuinely uncertain COMMIT must return the original candidate with the
direct attempt-bound outcome; only that live caller may verify the exact
persisted Grant and recover. Definite rejection and generic transport errors
are not authorization. The actual callback entry still verifies the
current Store-owned lease, revision, operation and Grant, including Managed
frontier consumption where applicable. No new schema is introduced. Upgrade
matching Store adapters together, after draining or reconciling old writers;
there is no split-admission compatibility path.

## Native post-Create execution authority (pre-stable hard cut)

For ordinary, non-Managed Root Resume using the concrete Agent, its exact
Runtime and native canceller, no actual independent accounting obligation
and no externally bound Lease, Harness no longer admits or retires an
independent Resume dispatch. An unresolved Interaction continuation still
blocks the command; the presence of an unrelated handler does not change
the execution authority. An unresolved original opaque Host dispatch returns
`harness.ErrExecutionOutcomeUnknown` before entering another Agent callback.
The frozen Invocation and original Host effect/cancellation evidence are
verified before native admission. Resume and
Cancel compete on the same Runtime Run revision and Grant, not on a new Host
Resume Item. Terminal projection must settle any active native Grant from its
exact original callback evidence, even when reopened through a different Host
composition. An unknown callback remains fenced.

For the same native composition, explicit allowance is a guarded Kernel control
CAS, not a physical dispatch; `NewAllowanceDispatch`, `CommittedAllowanceDispatch`
and their extra journal correlation marker are removed without aliases. A lost
control reply does not certify no effect; re-observation and a new explicitly
requested control remain subject to the original Run revision and state. Old
unresolved native allowance dispatches must be reconciled by the previous writer
before upgrading. Historical completed dispatch facts remain readable, and the
retired event namespace remains reserved against injection. No new schema or
new durable authority is introduced. Qualified Create, Managed recovery and
scoped Approval use native authority as described above; actual independent
Host/opaque operations retain their original fences.

## Unified Agent recovery profile (pre-stable hard cut)

Replace `agent.Dependencies.ManagedContextRecovery` with
`BoundedContext` and `ManagedRecovery: true`. Replace
`SummaryNativeRecovery` (both Agent and Session options) with the same
`ManagedRecovery` choice. Summary remains optional business functionality.
The original choice is frozen in Agent state as `managedRecovery`.

Only `managed-agent-obligations-v2` qualifies new Managed recovery.
Context-only, Summary-only and prior combined payloads cannot elect a
successor under the new execution semantics. Drain or reconcile old
in-flight runs with their original writer before upgrading; there is no
automatic persisted-source or ledger migration. No new SQL table is required
beyond the native accounting migration above.

Managed Model/Tool dispatch, receipt and terminal accounting use the ordinary
native transaction. A Managed CANCEL also commits Run cancellation, ledger
revocation and terminal lifetime release together, before the Host projection.
A lost pre-commit receipt is an unknown external effect, not a settled
ledger receipt that can be used to reconstruct the Run. The separate Host
ledger closure, revision-specific budget settlement APIs, and
`ApplyManagedModelIntent` alias are removed.

`ManagedRecoveryStore.LeaveManagedSafePoint`, `ManagedLeaveRequest`,
`ManagedLeaveTransfer`, `CompleteManagedRecovery` and its completion proof
are removed. Ordinary Model Claim advances the Run revision without a
separate invalidation write. Every admitted owned segment, ordinary or Managed,
must consume its original entry epoch exactly once. Custom
`OwnedPhysicalExecutionStore.CheckOwnedPhysicalEntry` implementations must
advance that epoch atomically under the Run/lease/grant lock before returning
success. A repeated entry or lost ACK is not permission to run another callback.
Ordinary mutations are denied before native entry. A sealed original ordinary
no-entry return closes that epoch without manufacturing a callback return.
A Managed successor that has not consumed entry keeps the original obligations
and selection; an entered successor with an uncertain outcome cannot re-enter.

Agent `RecoverManagedContinuation` and `CancelManagedContinuation` now accept the
observed native ManagedTransfer, not just a RunID. Recovery revalidates that
exact transfer before any admission or result consumption. Retired Host
reservation, activation and dispatch identities do not qualify native recovery;
old wire records are not upgraded into executable or completion authority.

`FinishChildExecution` now persists the native retirement receipt with the
original recovery evidence, exact Grant removal and release of its own native
Lease in one transaction. The managed closure is read from that receipt, not
written as a second mutable record. Borrowed Leases remain unchanged. An unmarked or uncertain
return cannot close a transfer. A closed successor must have its exact
retirement receipt; the old closed-but-active fallback is removed.
The independent retirement ACK transaction, its public API and successor-side ACK repair are removed.

Managed recovery no longer commits PARK or writes a Host recovery reservation.
The old PARK, Store preflight, and Host reservation APIs are retired.
`AuthorizeManagedContinuation` (or its qualified-frontier variant) reads the
original evidence and verifies the Host facts, not execution eligibility.
The Host port is `VerifyManagedOriginalDispatch`; the Runtime selects the
command and carries only its mode and original cancellation reason.
Managed successor admission now uses `BeginOwnedPhysicalExecution` through
`AdmitManagedContinuation`, including the ordinary Lease planner and commit
confirmation protocol. The separate Enable operation, claimant election, and
transfer-generation CAS are retired; incompatible old wire records are
rejected rather than decoded as current native evidence.
Ordinary Run mutations no longer write an additional invalidation record.
The native admission/cancel transaction revalidates the exact source, Store-time
expiry, original Grant and ledger and selects the sole winning command.
`CommitManagedCancellation` preserves the authorized user cancellation reason.
Managed closure is a native retirement fact. The Host verifies frozen
selection and projects the native result; `CloseManagedRecovery` and the old
Managed Host-dispatch closure writer/receipt are removed. A historical binding
is not current native execution eligibility; only the original native
transfer and Grant can authorize continuation.

This is a stopped-writer hard cut. Drain or explicitly reconcile legacy
Managed transfers, Host dispatch grants and reservation rows with the original
writer before using the new native-only path. Do not interpret old Managed Host
receipts as current execution authority. Host PostgreSQL New/Migrate rejects
legacy reservation rows even if closed. Kernel SQLite Open/migration and
PostgreSQL Migrate reject the retired Managed and retirement wire records;
use a fresh profile when the incompatible history remains. Historical SQL
rows are not deleted or synthesized.
Do not run old and new writers concurrently.
Owned Mark is also removed: `MarkOwnedPhysicalRecovered` and
`ReduceOwnedPhysicalSettlement` no longer exist.
`ChildExecutionStore.FinishChildExecution` now takes a
`ChildExecutionSettlement` permit. Owned Finish validates the private
full-Snapshot proof and persisted original callback return directly.
The borrowed parent-bound Mark remains an actual return witness, not an
Owned settlement phase. Both kinds of Finish require the private permit;
direct zero-permit calls cannot retire a marked child.
Only immutable final retirement receipts are observed after Finish.
The existing final wire fields are retained, not a separate execution phase.
SQLite Open/v10-to-v11 migration and PostgreSQL Migrate reject old incomplete
retirements rather than promote or discard them. A legacy Mark with no actual
callback-return evidence does not qualify for Finish. Existing active
Owned Mark rows, including ones with callback-return evidence, require
old-writer drain or reconciliation; the new writer does not consume their
intermediate Mark state. Old SQL columns are retained without new Owned
Mark writes. No additional DDL migration is introduced.
This is a hard cut; stop old writers and drain or reconcile old intermediate
Leave/Closure/Retirement protocols with their original binary before upgrade.

## SQLite bounded child-terminal recovery (v9)

Existing exact v8 Kernel databases require a stopped-writer, backed-up, explicit
`MigrateV8ToV9` (or `MigrateV8ToV9With` using the original encrypted connection).
Open never migrates and old/new writers must not mix. This adds an empty durable
relation delivery watermark table and an empty `callback_tool_returns` field
on existing physical Grant rows; no original execution or receipt is rewritten.
Earlier unpublished v9 trial schemas fail closed. Use the original v8 backup
or recreate trial databases.
Short-lived Hosts may retain the returned `Scheduler.ReconcilePage` cursor as
scheduling bookkeeping, not dispatch authority. Volatile queue acceptance is
not durable delivery evidence.

Tool outcome qualification is Call-scoped. The original executor or native
ledger replay must attest the actual result; middleware cannot replace its
receipt, rejection metadata or error identity, or qualify a persistence failure
by joining it to a recoverable refusal. A Grant retains its original control
custody; outstanding Call bindings independently identify held reservations
and settled receipts. Recovery must resolve every original obligation before
retiring the Grant. Historical empty bindings grant no new authority.

`harness.BudgetAuthority.VerifiedToolOutcomeVerifier` is removed. Compose the
original read-only `agent.ToolOutcomeVerifier` directly and retain the native
`BoundedBudgetAdapter` in the Tool chain; only Runtime settles a new held
reservation and encodes its original receipt. Newly admitted Call bindings
never accept old unsealed verifier-owned receipt bytes. The original approved
checkpoint or completed approval-policy decision and exact independent owner
result are bound to the original Call return; successor consumption does not
repeat approval. Staged original results qualify observation/control against
the same independent owner before local usage is incremented. Existing
opaque/legacy custody is not upgraded. Drain or quarantine old in-flight
executions before switching this unreleased cohort; no new SQL schema version.

Tool authorization is now committed before physical dispatch. The Agent's
private `toolAdmission` replaces the prerelease `requiredApproval` state:
evaluating, required, authorized, awaiting_capacity, or unsent. Evaluation intent
must be durable before an original policy callback; an unresolved decision
cannot be retired or replaced by a successor policy. A committed restriction
does not authorize dispatch. SharedBudget binds and reserves the original
scope before Tool middleware and physical dispatch intent. Capacity denial
does not mint a Tool receipt; a standalone bounded Tool adapter now returns
the native budget error instead of a synthetic pending result. Waiting
reservations can be re-admitted without re-evaluating committed approval,
but a missing, foreign, or already-dispatched original reservation cannot
be replaced. Earlier dispatched Children drain before any later approval
or capacity pause. Existing prerelease `requiredApproval` snapshots and
legacy WaitingInput states with unresolved physical Children are not
automatically migrated or granted recovery authority.

Local Tool permits now precede SharedBudget reservation. Physical intent is
committed at the first actual ToolChain entry rather than before waiting for
a permit or delivering a live observer event. The original no-entry witness
survives intent ACK and the final original-ledger, deadline, Context and
execution-owner checks; actual chain entry discards that witness unless a
complete original first-party denial subsequently proves no dispatch. A native no-send disposition
is persisted before releasing a permanently denied reservation or parking a
retryable one. `Coordinator.ResolveUnsentTool` checks the exact original
reservation and ledger revision, requires zero usage/no dispatch, and cannot
refund physical work or park a successor reservation. The original
`OwnedToolReturn.Unsent` flag can recover a committed marker whose ACK and
immediate cleanup reads were lost, but only under the exact original returned
Root Grant and snapshot. It is neither a provider receipt nor new control
custody. Caller cancellation before entry is a resumable no-send yield, not a
business cancellation of the Run. A live ToolStarted observation alone is
not a durable physical dispatch or receipt. Old unresolved markers without
original no-entry proof are not reinterpreted as unsent.

All native RunChain entrypoints (including managed continuation) now consume
the same invocation-bound admission return. A bounded Run Budget frame that
observes an elected cancellation and acknowledges its original projection
without entering Next records the actual native denial; only the exact
returned error from that invocation qualifies the existing original snapshot.
The existing whole-callback and native state checks remain mandatory for
Root/parented Grant retirement. This leaves the business Run and checkpoint
unchanged for the elected Kernel cancellation. Opaque errors, masked or
augmented denial returns, and failed projections remain unqualified.

The actual native Tool Budget Dispatch now checks exact original reservation
identity and elected Ledger cancellation in its CAS transition, not a second
read-before-send guard. A definitive native denial before Next records the
same private admission return identity as the Run Budget frame. The original
Tool attempt must return that exact error, no Tool result and acknowledged
receipts for every entered first-party layer. Only then can the existing
unsent disposition and `OwnedToolReturn.Unsent` close or recover the original
physical marker. An outer bounded Timeline may record the entered attempt's
Started/Failed observations, but no physical result or charge. Elected
Harness cancellation can consume sealed no-send proof through existing
deferred cleanup without new execution or provider verification, including
when earlier original child receipts still need to drain. Unknown Dispatch
write outcomes, opaque entered layers and failed projections remain fenced.

Original receipt consumption and owned retirement are now one resumable
cleanup contract. `RootDeferredCleanupEligibility` observes either the
active returned Grant (including when every physical obligation has already
been consumed) or the exact unique final retirement receipt for the current source.
`ReconcileRootDeferredChildren` reuses the existing retirement protocol for
the retirement-only phase and accepts an optional original cleanup scope to
bind an earlier observation to the same Grant and callback completion.
Ordinary three-argument calls still work; method values/interfaces with the
old fixed signature must be updated. The shared Kernel returned-root facts
checker receives the active-grant predicate from its Store and validates a
final receipt with the exact source, epoch and Lease-disposition selector.
A historical receipt cannot authorize a new callback or later source.
The elected Harness cancellation consumes the same original evidence after
a lost recovery CAS or Finish response, including before terminal
projection of an already committed business failure.

## PR #154 — Model original evidence and settlement qualification hard cut

Model intent, logical budget reservation and physical sampling hashes now bind
versioned original-byte evidence, rather than compacted JSON. The shared v2
codec distinguishes missing RawMessage fields from explicit JSON null and
preserves their original bytes across Agent State, Model identity and
SharedBudget receipt persistence. Required missing fields carry a sealed
absence marker; omitted optional fields remain absent. The Agent State and
Model identity/receipt evidence domains advance to v2. Old v1 State, active
Model intents and unsealed or v1 Model receipts are not migrated or rehashed. Drain or quarantine
in-flight runs before switching all writers to the new SDK cohort; do not mix
old/new workers or infer new execution authority from old receipts.

`agent.BoundedBudgetPorts` no longer delegates Model usage settlement,
qualification validation or receipt decoding to Host callbacks. Hosts retain
scope, pure planning and projection. The Runtime commits original Model
receipt qualification and actual charges in one ledger CAS; accepted response
evidence is lossless, rejected response evidence remains billing-only. Native
settled qualification takes precedence over external Provider evidence during
recovery.

## Root / Named AgentSpec: one execution capability shape

`ConfigSnapshot` and `NamedAgentSnapshot` now embed the same `AgentSpec` for
Model, ModelOptions, Instructions, output schema, local/hosted Tool grants,
InitialToolKeys, selected Skills and enforceable limits. `NamedAgent` embeds
that same spec and adds only member identity and Host-only Tool registrations.
**Go composite literals must use `AgentSpec: AgentSpec{...}`**; duplicated old
fields are not retained as compatibility aliases. Root and child requests
share one validation and native mapping; the original Runtime and Handoff
continue to execute, fence and recover Runs without another executor.

The private frozen Config hash/ID changes for new Starts. New hosted grants
and named output contracts also change the original immutable Context/Handoff
identity. Existing in-flight Turns must not be reinterpreted using new Host
configuration; no historical data migration is needed for this pre-stable
hard cut. Root Hosted Tools require original explicit version grants and a
matching provider-owned catalog; Named Agents may request independent strict
JSON Schema output only when their selected Model positively attests support.
Cancellation, approval, budget and physical receipt authorization are unchanged.
The separate per-Invocation `CallAllowance` and `AutoAllowance` are bound to
its original immutable Invocation input and reused by RetryInvocation; absent
spending grants must not be inferred from a newly selected Host configuration.

## PR #149 — Checkpoint and native Agent State physical evidence hard cut

`agent.Runner` now seals the original Tool/Provider JSON RawMessage bytes at its
single `runState` persistence boundary. The private `_originalStateEvidence`
field (`agent-state-opaque-v1`) binds bytes to their exact original nested
field positions and typed State digest. A missing or contradictory seal is
not an authority for Agent Model/Tool resume. The PostgreSQL/SQLite Harness
Checkpoint payload similarly uses `checkpoint-opaque-v1` to retain raw evidence
that ordinary JSON serialization would silently rewrite.

This is a pre-stable **persisted payload** breaking change, not a new Runtime
execution or permission protocol. There is no history to migrate: use fresh
Kernel and Harness state, and never mix old/new binary workers for the same
pending Run. No fallback to unsealed old State, no replay-data guessing and no
loosening of Provider signed reasoning/Tool argument verification. Existing
Kernel lease/CAS, original execution receipts, cancellation and budget grants
remain authoritative. Artifact JSON keeps its already-defined canonical
content protocol.

## PR #146 — Named Agent capability selection and child Skill isolation

The recommended `OpenAgentSession` now supports a finite
`AgentSessionOptions.NamedAgents` roster. The Host freezes each member's
original Model, Version, Tool/HostedTool grants, Skill snapshots, per-call
approval policy and limits in `Config.DelegationPolicy.NamedAgents`.
The child `harness.read_skill` is authorized from the **original Handoff
Invocation and relation**, not from root Config.Skills or a mutable Host Skill
catalog. Already admitted child Runs cannot inherit a subsequently changed
roster or privately selected Skills. Config hashes and child Handoff
Instructions intentionally change for new Named Agent selections; do not
reinterpret or silently resume a preselection Turn with newly added grants.
`HostedTools` and `ToolDiscovery` in the standard Session only compose existing
native ports; they cannot mint a provider capability or evade the frozen
catalog version. This is not a Role interpreter, generic Feature executor or
compatibility bridge. Existing Sessions without a named roster retain their
original Root/explicit-Handoff behavior and frozen identities.

The PR branch also merges already-landed main PR #148 for optional encrypted
SQLite Kernel/Harness files. The two original authorities, strict Harness
Schema v3 and no-auto-migration rule stay unchanged; encryption keys are Host
owned and must not be persisted in the Named Agent Config or Tool metadata.

## PR #146 — Agent-only Invocation identity hard cut

**Breaking pre-stable Go, SQL, HTTP, TypeScript and persisted event schema:**
there is no selectable Runtime Capability anymore. Delete
`Invocation.CapabilityKey`, `Invocation.DefinitionVersion`, the generic
`InvocationID(turn, parent, capability, request)` helper,
`CapabilityAgent`/`RuntimeCapabilityVersion`, and the corresponding
`capability_key`/`definition_version` SQL columns, JSON fields and client
`HarnessCapabilityInvocationDTO`. The sole typed identity constructor is
`AgentInvocationID(turnID, parentItemID, requestID)`, and the public DTO/schema
is `HarnessAgentInvocationDTO` / `HarnessAgentInvocation`. The persisted
Timeline Item kind changes from `capability_invocation` to `agent_invocation`.
This is a **hard cut without a compatibility adapter or legacy reader**.
The fixed original Start failure code also changes from
`harness.capability_start_failed` to `harness.agent_start_failed` (no alias);
callers must use the native Agent error code and the unchanged physical
no-effect evidence, never classify arbitrary Model errors as safe failure.
Actual Tool definition versions, HostedTool grants and their approval/recovery
fingerprints remain necessary and are **not** deleted.

**Identity integrity:** Agent Invocation IDs deliberately retain the immutable
private `runtime.agent` **hash-domain separator** so already issued Agent
Invocation and physical Run IDs remain stable. It is not a selectable Host
Capability or a persisted interpretation field. The Root `AdmissionHash` and
Config ID **do change** because the obsolete generic Capability descriptor is
no longer hashed into newly admitted Starts. Never resume an old Turn with a
new Start Config or substitute a new `AdmissionHash`; require the original
Actor, frozen InputHash, Attempt, ownership chain, Kernel lease/receipt,
Handoff root bindings, cancellation and no-effect proofs as before.

**PostgreSQL migration is manual and destructive.** Stop all writers, safely
settle or quarantine pending Provider/Tool/remote outcomes, retain a matching
Kernel + Harness backup and explicitly retire all pre-cut Turn/Invocation,
Item, Budget and ManagedRecovery execution records. Then apply
[`docs/migrations/retire-harness-capability-shell.sql`](migrations/retire-harness-capability-shell.sql)
under exclusive locks. It rejects any historical non-Agent row, unknown
Invocation definition version or unretired execution evidence before dropping
both columns. `harnesspostgres.New` and `Migrate` explicitly reject an old
schema even when existing rows claim `runtime.agent`. Never rewrite the old
Capability value into Agent, drop original receipts or convert an outstanding
Application/Feature execution into a fresh Agent.

**Harness SQLite uses strict Schema v3** with the two obsolete Invocation
columns removed. It refuses v2 and older profiles on reopen; create a new
profile after retiring or separately preserving the old profile and its Kernel
store. There is no automatic SQLite file rewrite, on-open migration or
cross-file replay. The original Kernel/Harness backups and unknown physical
effects remain the Host's responsibility.

## PR #146 — one Budget execution and settlement protocol

**Breaking Go SDK hard cut:** the old
`harness.BudgetMiddleware` / `harness.NewBudgetMiddleware`,
`BudgetMiddlewareDependencies`, and its executable `.Run`, `.Model`, `.Tool`
and `.Name` methods are removed. The former separate convenience
`harness.NewBoundedBudgetAdapter` is also removed; no alias, implicit wrapper,
second reservation engine or plugin adapter is retained. A Host must construct
one `harness.NewBudgetAuthority(harness.BudgetAuthorityDependencies{...})`,
obtain `adapter, err := authority.Adapter()`, and install that **same** native
`*agent.BoundedBudgetAdapter` in the selected Run, Model and Tool middleware
chains. Supply `authority` to `harness.Dependencies.Budget` for original
Child/remote capacity admission and trusted Tool/model receipt verification.
The recommended `OpenAgentSession` constructor applies this composition
without a second manual recipe.

`BudgetAuthority` is **not a Middleware**; it owns the ledger Store, frozen
scope/ancestry, token-admission planning, HostedTool limits, durable receipt
read/repair and projection. The sole native Agent Adapter controls physical
Model and Tool reservations, dispatch, completion, and scoped callback proof.
`agent.NewRunner` now rejects mixed native Budget Adapters or duplicated
Budget middleware entries on the same callback chain, while allowing the
same exact instance in selected Run/Model/Tool chains. This is a pre-Start
configuration rejection; no old Run can be resumed by reinterpreting its
original callback identity.
Unknown physical outcomes remain held, cancelled/rejected Tools cannot create
charges without original receipts, and pre-Provider denied requests release
only their own matching original reservation. Callback-scoped, originally
frozen pre-send denials bind the original request and candidate in the native
Agent; an arbitrary Provider error, forged marker or changed caller request
cannot refund a dispatched operation. Untrusted Host Run middleware keeps its
own unresolved callback proof and cannot inherit this Budget settlement.

A pre-stable worker that still executes the old Budget middleware must be
stopped; reconcile unknown physical Model/Tool calls and durable reservations
against their original evidence before deploying the new adapter. Never
blindly repeat a Provider call, reinterpret a receipt, rotate a frozen
reservation ID, or silently run a legacy second executor. No new budget table,
Kernel state, implicit migration or wire status is introduced.

## Context Sampling hard cut — one active bounded Context execution path

**Breaking Go SDK surface (pre-stable):** remove the previously exported
`agent.NewSamplingBoundedContextAdapter`, `agent.SamplingContextPorts`, the
`SamplingPlan` / `SamplingEvaluation` family and
`agent.Dependencies.ContextPreparation`. The synchronous Sampling planner had
no production Host implementer or call site in this repository; it was a
second, independently checked model-preparation/callback path that could never
be selected by the supported Harness Session. Its private `prepareSelectedContext`
branch and unused tests have been deleted, not redirected through a bridge.

**WorkingState Summary remains supported.** Native summary orchestration,
`ContextSummaryPorts`, `ManagedContextRecovery`, `SummaryNativeRecovery`,
normal bounded Context compaction and original physical-effect/Context commit
proofs are unchanged. Shared Cursor/Turn/receipt types formerly named
`SamplingTurn`, `SamplingCheckpointRef`, `SamplingCursor`,
`SamplingCommitReceipt` and `SamplingBindingReceipt` are now Summary-owned
`SummaryTurn`, `SummaryCheckpointRef`, `SummaryCursor`,
`SummaryCommitReceipt` and `SummaryBindingReceipt`. Their persisted JSON
fields, frozen identity and original commit/ACK behavior are unchanged.

If an external pre-stable Host uses the removed Sampling-only API, stop its
workers and reconcile all outstanding original callbacks before upgrading;
select the existing bounded Context/summary APIs for new Starts. Do not
pretend an unknown Sampling callback completed, alter frozen metadata or
retrofit an outstanding Run. There is no SQL migration or legacy decoder.

## PR #146 continuation — one Agent Session and lazy Skills

**Breaking pre-stable Config/Context and Go Session contract:** remove the
inert `ConfigSnapshot.MemoryPolicy`/`memoryPolicy` metadata. Nonempty old
values change the Config hash and cannot be silently reinterpreted after
reopening. Stop old workers, drain or explicitly reconcile the original
execution and back up its evidence before upgrading. No memory executor,
compatibility reader or migration bridge is introduced.

`Config.Skills` now freezes the same revision, content and hash but presents only
a bounded manifest in the model's Context. Models access selected Markdown
via the new, original-Run-authorized `harness.read_skill` Tool; this changes
model-visible Context fingerprints/requests and requires fresh authorized
admission for pending old Skill execution. The full Markdown remains durable
in the original Config and is never read from a mutable Host directory.

The standard `OpenAgentSession` supports `SharedBudget`, `MemberTools` with
exact per-member-version grants, local same-Runner SubAgent routing, `Cancel`,
`Retry`, `CancelSubtask`, `ResolveSubtaskApproval` and `GrantCallAllowance`.
A shared-budget Agent cannot use an unmetered independent ChildRunner. The
same original Kernel lease/receipt, Harness ledger and Host Actor checks remain
mandatory.

Q1 closure also makes the original Tool policy a pre-dispatch Resume/Approval
binding: matching Tool keys with changed definition version, approval,
side-effect policy or member grant cannot run the old Attempt. The Agent's
pending Tool catalog fingerprint separately fences in-place schema/name drift.
Selected Skills use the frozen Context `MaxToolResultBytes` for actual page size
and accept explicit zero offsets without granting a general archive reader.
Approval-gated read Tools cannot join autonomous exploration. The original
resolved SharedBudget presence/limits and delegation depth are also checked
against each reopened Session, reusing Harness's original pure execution-policy
resolver. These changes add no new SQL columns or run states; Harness SQLite
Schema v2 and the checked PostgreSQL cutover still apply.

## 2026-11-23 — Agent-only Harness Invocation / unified Session

**Breaking Go, HTTP, TypeScript, PostgreSQL and desktop SQLite contract:**
`Invocation.ExecutionClass` and `HarnessExecutionClass`/`executionClass` no
longer exist. Only original `runtime.agent` Root Invocations may rotate an
Attempt. Legacy Application/Workflow/Team invocations must be drained or
retired; old executors must stop. No legacy deserializer or Feature no-effect
compatibility shim can authorize new effects. The native Agent pre-dispatch
proof, original receipts, physical grants, approvals and cancellation fences
are preserved. PostgreSQL upgrades require the explicit checked SQL cutover in
`docs/migrations/retire-harness-execution-class.sql`; Harness SQLite is now
Schema v2 and rejects prior development profiles rather than silently upgrading.

`OpenAgentSession` supports frozen selected Skills, Host policy-enforced
per-call Tool approvals and a Host-authorized SubAgent ChildRunner with original
RunRelation. Shared budgets and member-specific private Tool delegation still
require explicit advanced composition. This is one Agent/Child Agent Loop,
not a new Harness interpreter.

## 2026-11-20 — Separate cancellation elections, Host effects and no-dispatch settlement

**Breaking Harness Store and recovery contract:** implement required
`Store.SettleUncreatedRoot` (superseding the cancellation-only capability).
It atomically projects the original failed/cancelled Root Invocation and Turn
under the existing admission lock. Recheck the private original witness, full
globally indexed physical receipts, immutable Attempt, any active intent and
budget closure. Native cancellation intents require the original Runner-bound
Attempt; raw Store clients cannot elect native control. Do not synthesize a
Kernel Run or register an unstarted first Root in the budget ledger.

Custom Store `AppendItem` must also consume the private cancellation-effect
admission capability under that Turn lock, using
`ValidCancellationEffectAppend` and complete global receipt children. An active
Host claim is exclusive across the original intent's cleanup scope; ordinary
Artifacts/Diagnostics cannot mint or squat in claim/receipt IDs. Final fence
completion must recheck `CancellationEffectsSettled`. A public same-ID terminal
Run, current native Runner, Root busy witness or lease expiry cannot sign for
unknown Host cleanup. Native control retains its separate original Kernel
CAS/physical-grant protocol, rather than gaining a second cancellation owner.

New intents contain the fixed `effects_v1` protocol and native/Host route class.
An unresolved old intent without that source remains quarantined; the SDK never
backfills authority from deployment configuration. **Stop old writers and drain
or explicitly reconcile their original unknown operations before rollout.**
Retain backups and unresolved historical receipts; do not reset an intent to
restore admission. Closed historical receipts retain their original meaning.

A custom `RuntimeCanceller` obtains `CancellationEffectFromContext` before
dispatch. For crash/unknown recovery, explicitly implement optional
`RuntimeCancellationReconciler` with a stable owner ID and read-only exact-effect
outcome lookup. Ordinary retries never reissue an unknown Cancel operation.
`NoEffect` must permanently exclude dispatch by delayed original callers, not
merely report that a remote task is currently absent. Unknown cleanup is HTTP
409 `harness.cancellation_outcome_unknown`. Explicit mixed RunKind cancellers
may forward native child-busy no-effect only when that callback did no Host
cleanup; that proof never covers subsequently dispatched child effects.

Initial control and recovery now share typed no-dispatch proofs for Waiting,
Started-before-Invocation and prepared Handoff targets. Opaque legacy Started
records and remote missing Runs remain unknown, while genuine initial Accepted
Roots can be cancelled without a separate physical Start or a synthetic Run.

The new facts use the existing Harness Item ledger and payloads; no SQL DDL or
native SQLite Kernel schema change is introduced (SQLite remains v8). This is a
protocol hard cut, not an automatic data migration or a compatibility alias.
See [cancellation protocol governance](audits/2026-11-20-pr131-cancellation-protocol-governance.md).

## 2026-11-17 — Independently version Provider Transport

**Breaking Go import/module boundary:** `agent-runtime-provider/transport`
no longer exists. Import
`github.com/orz-i/Gaoge-Agent-Runtime/go/provider-transport` instead and require
that independent module at an explicitly reviewed commit or published version.
There is no alias, forwarding package or second copy. The original encoders,
stream parsers, media operations and their fixtures are moved without changing
wire semantics. This is not a service endpoint change or a persisted schema
migration.

The independent module has its own `go/provider-transport/VERSION` and future
`go/provider-transport/v<version>` tags; Runtime root/module tags do not release
it. Its initial `v0.1.0-beta.1` is unreleased. The SDK's OpenAI/Anthropic
`model.Client` adapters remain in `agent-runtime-provider`; they are distinct
from this host-neutral transport. A Gateway consumer must remove its old SDK
requirement after updating imports and validating its entire dependency graph.
Pinning the old SDK indefinitely is not the extraction's completion condition.

Use `make provider-transport-check` for isolated-source tests and a clean public
consumer. After pushing a candidate, use
`node scripts/check-provider-transport.mjs --revision=<full SHA>` to resolve the
remote module without any filesystem replacement. `--published` requires the
independent tag to exist; it is not a local build substitute. The separately
versioned module still requires Host network policy, authorization, media
materialization, billing and original-effect reconciliation. See
[ADR 0019](adr/0019-independent-provider-transport.md).

## 2026-11-17 — Remove Runtime Role catalog and unify Host-selected Agent delegation

**Breaking Go/HTTP/TypeScript and sealed Config contract:** Harness no longer
owns a Role directory or Role-to-Model/Tool/Skill policy interpreter. Remove
`RoleSnapshot`, `ConfigSnapshot.Roles`, the Role-aware ModelRequestPreparer,
RoleID/RoleRevision/RoleName on Handoff/Delegation/Subtask, and the derived
HTTP delegation-role listing. The manual Subtask request, TypeScript
`createSubtask`, and model-visible `harness.delegate_agent` Tool accept
`memberID` and `goal`, not `roleID` or model-supplied `toolKeys`.

The Host resolves and authorizes a Named Agent before delegation, using the
existing `agent.StartRequest` to supply optional Model, ModelOptions,
Instructions, local ToolKeys, versioned HostedToolGrants and Limits through
trusted Go `DelegateRequest.Agent` or `DelegationToolPolicy`. Those fields
are deliberately excluded from Tool JSON: the model can request a named
member, but cannot grant its own capabilities. Runtime freezes the resulting
original ChildRunner route and execution scope, verifies parent Tool policies
before local transfers, caps child limits, and preserves grant, budget,
physical receipt, cancellation and wait-recovery fences. SharedBudget applies
to MemberID-only delegations without a Role directory.

**Follow-up authorization hard cut:** Compose exactly one Host policy through
`harness.Dependencies.DelegationPolicy`. `NewDelegationToolHandler()` no longer
accepts independent policy arguments, and `ManualDelegationPolicy` is removed.
The policy authorizes model Tool, direct Go, and HTTP/manual member requests;
without it new delegations are denied before any child effect. Durable Waiting
and Started Tool intents reuse their original authorization on recovery.

**Child budget enforcement:** The Host's `agent.StartRequest.Limits` is frozen
as local Agent call/token limits plus `handoff.Delegation.SubtreeLimits` for the
Turn-wide shared ledger. Child-run, concurrency and descendant ceilings are
accounted by that ledger, not discarded to satisfy Agent-local validation.
`MaxCostUnits` and `MaxStateBytes` are not measured by this Harness budget
meter: setting either on a SharedBudget or selected Child Agent is rejected
before execution, including when resuming a frozen Waiting delegation. Those
fields remain available to other Features that can meter them. Existing
persisted Harness Turns using these unsupported hard limits must be retired
before this pre-stable upgrade; no silent reinterpretation is performed.
Requesting subtree-only limits without `SharedBudget` also fails closed. Nested delegates
inherit their *immediate* parent's frozen Model and ModelOptions unless the
Host explicitly selects another Model.

**Child Tool boundary:** No Context Archive reader or other Harness Tool is
implicitly injected into `ToolKeys` / `InitialToolKeys` for a delegated Agent,
including nested children. Only explicitly authorized child Tools can be
frozen; the existing isolated Context Artifact Handler remains unchanged.

**Upgrade:** nonempty persisted Role catalogs change sealed Config identity;
legacy Role-bearing Handoff Invocation inputs fail closed even if their stored
Run and Member IDs match. Drain or explicitly retire those prior Turns and
reconcile unknown external effects with their original code. There is no
Role-to-Member migration or compatibility interpreter. Ordinary Role-free
Agent/Turn definitions are not rewritten by this change.

## 2026-11-17 — Remove Runtime Workbench and Topology display contracts

**Breaking Go/HTTP/TypeScript API:** Delete Core `workbench`,
`adapters/topology`, A2A's Workbench `TopologyProvider` and the optional
HTTP `GET /runs/{runID}/workbench` route, Handler Workbench injection,
OpenAPI Workbench/Topology schemas and TypeScript `runs.workbench`/DTOs.
There is no compatibility bridge or replacement SDK presentation framework.

Hosts build their own product detail, timeline and topology views from
`GET /runs/{runID}`, `GET /runs/{runID}/events` and
`GET /runs/{runID}/feed`, subject to existing Host authorization and public
redaction requirements. The A2A Shadow state decoder remains on the real
execution/identity-proof path; remote target binding and Handoff physical
receipts are not changed. Public Run snapshots retain Checkpoint identity,
status and timestamps, but withhold opaque Checkpoint `payload` (`null`) and
`response` (omitted); the original durable values remain unchanged. No
persisted Run/Turn/Store data is migrated.

## 2026-11-17 — Remove Core Host Bootstrap / Compose / Feature metadata

**Breaking Go API:** The pre-stable `agent-runtime/bootstrap` and
`agent-runtime/compose` packages, configured bootstrap example and
`kernel.Feature`, `kernel.FeatureDescriptor`, `kernel.WorkerFeature`,
`kernel.Capability` and related `Descriptor()`/capability constants are removed.
The Core Go module no longer imports the Koanf YAML/environment configuration
stack. No compatibility aliases or replacement container are introduced.

Hosts now explicitly assemble Stores, Agents, Tools, Model clients, optional
Handoff/Continuation and telemetry with their existing constructors, and
control Worker `Start`/`Close` in their own application lifecycle. The
`continuation.DeliveryQueue` contract retains the real leased queue methods
without requiring generic Feature metadata. Kernel Run state, execution
leases/CAS, original Handoff identity and replay/cancellation proofs are
unchanged. Existing binaries using deleted Go symbols must update their Host
wiring; persisted Run/Turn/Store data is not transformed by this change.

## 2026-11-16 — Native Child Capability / RunRelation hard cut

**Breaking Go/HTTP/TypeScript contract:** Harness no longer starts, retries,
resumes or cancels an arbitrary native Child Capability. The sole first-party
child creator is the original Handoff Delegation path, which retains its
fixed ChildRunner, parent Attempt, approval, cancellation and receipt proofs.
The native `Runner.ResumeInvocation` method, child Retry path, HTTP
`/harness/turns/{turnID}/invocations/{invocationID}/retry` endpoint, TypeScript
`harness.turns.retryInvocation`, and `runrelation.KindCapability` are removed
without aliases. `Runner.RetryInvocation` and `Store.RetryInvocation` may rotate
**only** the original root Agent; Handoff Child Run IDs cannot rotate.

Existing persisted `capability` RunRelation rows are not interpreted as
Delegations. The continuation projector/reconciler and native physical-control
entrypoints reject them, rather than silently waking another Run. Before the
upgrade, drain or explicitly retire old native Child executions and reconcile
any unknown external effects using their original code. No automatic Run ID
conversion, data rewrite or compatibility bridge is supplied. The existing
`Kind` and `ExecutionClass` durable discriminators remain for rejection of
old records; their storage columns are not dropped.

## 2026-11-16 — Harness Application execution interpreter removed (hard cut)

**Breaking Go API and persisted execution contract:** The beta.24 candidate
removes `StartApplicationTurn`, `StartApplicationInvocation`,
`ExecutionApplication`, the Application Executor/Reconciler, the Command Catalog,
`ConfigSnapshot.Commands`, and the dedicated `harness.invoke_capability` Tool.
The previous one-variant `CapabilityInvocationMaterializer` simplification is
**superseded**: the entire native Application execution branch is gone, not
renamed or wrapped. HTTP no longer exposes its special unknown-outcome code;
the TypeScript Harness execution class now admits only `agent`.

The single Agent/SubAgent loop, Host Interaction callback/reconciler, normal
Host-provided Agent Tools, Kernel Run/lease/CAS/receipt contracts, and
RunRelation ownership remain. The retained `ExecutionClass` storage field
accepts only `agent`; a retired `application` record must fail closed rather
than be reinterpreted as a physical Agent Run.

**All historical Harness ConfigSnapshot hashes change**: previous sealing
serialized a `commands` member even when empty; its removal changes the
canonical input and derived ContentHash/ID for Agent-only Turns too. Drain
or explicitly retire *all* in-flight Harness Turns created with an older
sealed config, not merely Application Invocations, before deploying the
new code. Explicitly reconcile outstanding external Host effects using
the previous code; do not assume an unknown outcome performed no effect.
No compatibility bridge, silent data conversion or automatic destructive
migration is added.

## 2026-11-14 — Continuation Worker projector/reconciler concurrency

`continuation.Worker` now runs the committed-transition `Projector.Project`
and RunRelation `Reconciler.Reconcile` on independent, lifecycle-joined lanes.
Previously these two callbacks were serialized within the same worker loop;
now they may execute concurrently, even if the Host supplies the same object
for both interfaces. Host-defined implementations must synchronize only their
own shared mutable state. A given Projector or Reconciler is **not** invoked
concurrently with itself; the Worker does not spawn unbounded calls per tick.
This prevents slow A2A `GetTask` polling during relation reconciliation from
blocking the global transition outbox and unrelated Agent continuations.
`Close` continues to cancel and await all active work. Remote operations must
honor cancellation or bound their network calls; a stalled Reconcile still
blocks its own relation lane but cannot stop outbox Project or queue consumers.

See [the P1 follow-up audit](audits/2026-11-14-pr112-continuation-a2a-projection-isolation.md).

## 2026-11-14 — A2A Shadow remote identity hardening (P1 follow-up)

For any Shadow Run already bound to a remote Task, `GetTask`, `CancelTask`,
`SendMessage` Task and Message results must preserve both the exact original
Task ID and Context ID. Messages returned for a bound Task must explicitly
carry both matching identifiers; a message with an absent `taskId` is not
sufficient authority to settle a previously bound remote Task. Nested Task
status/history messages may omit their own IDs, but any explicit foreign ID
fails closed; artifact projection must identify the same Task/Context.

A mismatch returns `ErrRemoteBindingChanged` without changing the bound
identity or completing the Shadow Run. A resumed message may already have
crossed the transport boundary: its durable pending identity is retained rather
than being silently retried or falsely marked completed. Reconcile the original
Task ID through a verified `GetTask`; never accept an unrelated remote Context
or reset the pending effect on a generic mismatch. Initial direct Message
responses without a previously bound Task remain valid.

See [the A2A P1 follow-up audit](audits/2026-11-14-pr112-a2a-shadow-identity-followup.md).

## 2026-11-14 — BREAKING CHANGE: remove composite orchestration; SubAgent only

**This is a hard removal, not a deprecation or a feature toggle.**
`go/agent-runtime/{team,groupchat,workflow}`, their HTTP modules,
TypeScript `teams`/`workflows` and Workflow Definition DTOs, native
Continuation/Topology bindings, Harness root/child start/retry/resume modes,
GroupChat handoff Tool, Workflow wait/compensation interpreter and dedicated
SQL Definition Store are deleted. `ExecutionTeam`, `ExecutionGroupChat`,
`ExecutionWorkflow`, their capability keys and corresponding `KindTeamMember`,
`KindGroupChatSpeaker`, `KindWorkflowEffect` are no longer accepted as
first-party execution/ownership contracts. Agent/SubAgent delegation and its
own Join semantics remain; there is no replacement composite interpreter.

**Upgrade is not in-place execution-compatible:** an old Team, GroupChat or
Workflow Run cannot resume, compensate or dispatch on this version. Before
upgrading, quiesce old workers, reconcile all possible external effects, and
explicitly drain/cancel/abandon such Runs using the old matched binaries and
storage. Do not reuse their Run IDs as Agent/SubAgent IDs and do not assume
that a successful Store migration proves recoverability. There is no legacy
codec, fallback resumer, alias, feature flag or automatic SubAgent conversion.
Existing `agent_workflow_definition_heads` and
`agent_workflow_definition_revisions` are no longer mapped; they may be
removed with the **operator-approved** SQL in
[`docs/migrations/retire-obsolete-orchestration.sql`](migrations/retire-obsolete-orchestration.sql)
after backup and reconciliation. The standard migration does not drop data.
Old HTTP/TypeScript consumers must be upgraded alongside the SDK.

See [ADR 0018](adr/0018-subagent-only-orchestration-hardcut.md) for the sole
supported architecture and the acceptance criteria. Prior dated notes below
remain a record of *superseded pre-stable behavior*, not current support.

## Unreleased — atomic Root-owned retirement

Custom Root Store adapters must implement or forward `kernel.OwnedRetirementStore` on the same transactional backend as native execution and owned scope storage. Missing capability is rejected before dispatch; no unsafe legacy fallback remains. Built-in Memory, SQLite and PostgreSQL are upgraded together; default and borrowed-lease configurations remain supported. See [the migration and acknowledgement boundary](releases/unreleased-owned-retirement-ack.md).

**Policy:** Before a stable release, incompatible architecture/contract changes are permitted when explicitly decided. They must remove old shims/fallbacks rather than retain parallel protocols, document deleted symbols and persistence impact, and pass SDK consumer and recovery tests. A published Beta tag is immutable; publish changes in a new prerelease.

## 2026-11-12 — Issue #107 seventh independent review: physical self-fencing and Attempt receipts

The seventh independent audit locked Runtime `71bad5d` and Gaoge
`c7759dc` and reproduced four P1 variants. Workflow.Cancel called an
external compensator without physical Store admission; a parented child
with a live physical Grant could still Cancel itself or accept an
unbound Apply; an earlier truthful `PhysicalNoEffect` was reused for a
later ambiguous external attempt, allowing a duplicate write; and Root
Agent Start ran arbitrary Host RunMiddleware before a duplicate Kernel
Create failed.

**Physical execution authority is now self-owned.** Every admitted
parented Agent or Root/child Workflow Grant is indexed against its own
Run ID *and* every immutable ancestor. An external Cancel, Control,
ordinary Apply or lease-bearing mutation cannot alter the executing
Run without its original first-party, per-revision
`PhysicalApplyPermit`. This permission is opaque to third-party
callers; the Store validates it under the same authoritative
transaction that writes the state. A rejected direct Kernel Cancel
does not revoke a current ExecutionLease epoch before reporting
`ErrChildExecutionBusy`. The same invariant is tested on Memory,
GORM PostgreSQL, native SQLite and real PostgreSQL 16 with an active
execution lease, not solely on one process-local mutex.

**Workflow cancellation is a physical feature execution.** The public
`Workflow.Runner.Cancel` now acquires its original
`BeginChildExecution` Grant before writing failure intent or issuing
compensation Effects, and holds it through first-party persisted
effect receipts and the final terminal CAS. An unacknowledged
external undo cannot be treated as successfully cancelled or
released by a concurrent Kernel writer. Compensation uses the
original Workflow physical settlement protocol; it cannot bypass
the Store via a direct Host executor callback.

**NoEffect is per physical Attempt.** The persisted Workflow Effect
State now records `physicalNoEffectAttempt` alongside the explicit
`physicalNoEffect` marker. An original, trusted no-effect response
may schedule the *next* Attempt, but it certifies only the prior
pre-dispatch failure. A subsequent ambiguous send resets that
prior proof and leaves the original physical Grant quarantined.
Neither timeout nor a generic error constitutes no-effect evidence.
This is an intentional pre-stable Workflow State JSON contract
change, without a new SQL table or schema version.

**Root Agent Start creates the immutable Run first.** After the pure
native request/capability checks, Kernel.Create succeeds before the
first arbitrary Host RunMiddleware callback. Duplicate/conflicting
Root IDs are rejected without calling middleware. A middleware
that returns an error without reaching the native continuation
cannot present the newly created Run as proof that its possible
Host side effects were safely completed; Harness continues to
treat that physical dispatch as unknown. Root Agent's established
ModelInvocation, ToolDispatch and optional ExecutionLease semantics
are NOT replaced with the Workflow Root Grant: the two have
different pending-provider replay and recovery contracts. Their
remaining cross-feature Host middleware ownership boundary must
be evaluated in a later independent audit; this remediation is not
a declaration of complete Host exactly-once semantics.

**Validation and release limits.** The seventh independent audit's
minimal P1 repros are retained; cross-Store conformance covers
self Cancel, unbound Apply and preservation of original Agent
execution owner on a rejected control. First-party Agent and
Workflow positive paths, original Hosted approval/cancellation,
real PostgreSQL lock/Grant recovery and Go Race are mandatory.
The prior SQLite v3 / PostgreSQL `start_revision` hard cut remains
unchanged; no production migration has been attempted. The
separate Gaoge #69 ProviderReplay conflict, old SDK gitlink,
actual PR-head CI and final independent reviewer approval remain
NO-GO gates.

## 2026-11-12 — Issue #107 sixth independent review: version-bound Root/Child physical admission

The sixth independent review locked Runtime `30ad120` and Gaoge
`c7759dc` and found the remaining physical authorization gap:
Workflow.Resume and ResolveWait verified a loaded Run revision R, then
called `BeginChildExecution` with only the child ID. A concurrent worker
could advance R to R+1 while status remained Running or WaitingInput;
the old interpreter would send an external Effect and only later fail
its Kernel CAS. A pure stale Wait CAS could conversely retain an UNKNOWN
physical Grant forever although no Effect was ever dispatched. Root
Workflow skipped the physical Grant entirely, allowing duplicate queue
workers to execute the same Effect twice. A completed Workflow with a
committed post-callback settlement marker but lost ACK had no reliable
recovery API after restart.

**Unified execution authority:** Kernel `ChildExecutionGrant` now seals
`ExpectedRevision` as well as the immutable Run ID. The Store must
atomically validate the exact original revision, current status, owner
ancestry and active Grant exclusivity before admitting any physical
callback. Root Workflow obtains a durable self-owned Grant, not a
parentless exception. A root-scoped Kernel Runtime carries a first-party
nonforgeable `PhysicalApplyPermit` so that its own legitimate state
transitions can commit while competing unbound writers are rejected.
Built-in nested Workflows explicitly drop their parent's root mutation
permit and obtain their **own** original child Grant. Root/Child effect
issuance, cancellation and outcome settlement now share the same Store
physical admission authority on Memory, PostgreSQL and SQLite.

**Effect outcome policy:** A Workflow EffectExecutor must return a trusted
completed receipt or an explicit `PhysicalNoEffect` attestation on
`DispositionFailed` to permit retry or compensation. Unknown remote
`DispositionPending`, timeouts and ambiguous effects retain the
original durable Grant and may not be re-dispatched simply because the
Effect ID is unchanged. A purely pre-dispatch interpreter failure can
be settled only when the first-party interpreter confirms it invoked
**zero** physical Effect callbacks in that segment. A replayable
snapshot cannot be inferred from an unacknowledged physical operation.

**Durable recovery:** `(*workflow.Runner).ReconcileChildPhysicalGrant`
checks the original persisted child/Root state, exact original Grant
and prior Store-settled receipt without invoking any Effect. It can
release a completed callback after a lost settlement ACK and Store
restart. A clean-looking but still-running callback has no durable
post-return settlement marker and stays quarantined. Agent's existing
first-party recovery protocol remains separate but uses the same
Kernel physical Store contract.

**Schema hard cut:** PostgreSQL's `agent_kernel_child_effect_grants`
adds required `start_revision`, checked against the exact caller's
version at `BeginChildExecution`, `MarkChildExecutionSettled`,
`FinishChildExecution` and `LookupChildExecution`. Native SQLite
candidate Schema advances from experimental **v2 to v3** (strict
`PRAGMA user_version=3`, new `start_revision` column). There is **no**
automatic migration or compatibility shim. Hosts must explicitly
rehearse, drain and quarantine unresolved physical effects before
recreating a v3 Profile or migrating PostgreSQL off a drained instance.
No stable release or public beta.24 tag exists yet.

**Acceptance remains blocked:** New adversarial regressions cover stale
Revision Effect dispatch, Wait CAS with no physical effect, same-revision
Root double Resume, ACK-loss/reopen, cross-Store strict Grant identity
and original external NoEffect receipts. This is local governance, not
final independent merge approval. The Gaoge #69 full Hosted ProviderReplay
failure, its outdated SDK gitlink, exact PR Head GitHub CI and live
external-provider acceptance are separate NO-GO gates.

## 2026-11-12 — Issue #107 fifth audit: close remaining physical Feature admission paths

The fifth independent review of Runtime `3e2a2739` and Gaoge
`7a01b9db` reproduced three P1 authorization failures: a nested
Workflow custom Effect or Wait resume could execute after its parent
Kernel Workflow was cancelled; parented Agent RunStart middleware ran
BEFORE child Create/Grant and could issue external effects before a later
rejected Create; and real PostgreSQL `BeginChildExecution` admitted an
already Cancelled child after reading stale status before waiting on a
locked parent row.

**Uniform parented Workflow execution:** `workflow.Runner.StartRun`,
`Resume`, and `ResolveWait` now hold the original Kernel
`ChildExecutionGrant` throughout interpreter segment execution, custom
EffectExecutor callbacks, nested Subworkflow dispatch and Host telemetry.
The same Store admission competes atomically with terminal mutations of
every immutable Kernel ancestor. A Workflow settlement proof uses its own
first-party domain; an Agent receipt cannot settle a Workflow Grant.
Completed Effects require original receipts. An external
`DispositionPending` with no trustworthy local child/receipt retains its
Grant as UNKNOWN and cannot be resumed or cancelled as though no effect
began. Quiescent Waits, pre-dispatch segment yields and pending children
whose original same-Kernel Feature/RunRelation identity has been verified
can settle their synchronous callback without pretending unknown remote
effects are complete.

**Uniform parented Agent Start:** After pre-Create read-only input checks,
an original Host-defined `agent.Dependencies.StartControlPreflight`
must validate the frozen Workflow Effect, parent and original relation
before Kernel.Create when RunMiddleware is configured. Missing/denying
preflight rejects the parented Start BEFORE creating a child or pinning
a physical Grant. The Kernel then creates the child under its live
ancestor and acquires the physical Grant BEFORE ANY RunMiddleware,
Agent Model/Tool dispatch or Host observer callback. The Host repeats
the frozen persisted `OriginFingerprint` check inside its actual RunStart
middleware after admission. Pure Start preflight is not a substitute
for the physical Kernel Store Grant; arbitrary Host callbacks may not
perform external work in this read-only admission phase.

**Middleware Next lifecycle:** The Run, Model and Tool middleware chains
enforce one physical callback lifetime in addition to once-only Next.
A retained Next invoked after its parent middleware returns is rejected
before reaching the provider or Tool. A Next already admitted on another
goroutine must complete before the parent middleware can return and
release the enclosing physical Grant. Detached Host side effects that
ignore Next entirely remain Host-owned and require their own receipt
contract; Runtime cannot certify they were not executed.

**PostgreSQL child-lock linearization:** `BeginChildExecution` now
locks ancestor rows root-to-leaf and then explicitly locks/revalidates
the child Run's immutable parent, kind, tenant, Actor, Thread and
Running/WaitingInput status. The first unlocked child read is only
a tentative ancestry lookup. Any Cancel/Fail of the child while waiting
for its parent lock is observed before Grant commit. Existing Memory
and native SQLite stores already read live child state inside their
single authoritative writer locks. No additional database schema version
is added beyond the fourth-round hard cut.

**Verification and migration:** Original fifth-audit reproductions are
mandatory tests. Additional cases exercise unknown external Pending,
quiescent local nested Wait, original local Subworkflow child pending,
retained and in-flight Run/Model/Tool Next callbacks, Memory/GORM
PostgreSQL/native SQLite complete Workflow physical suites, and real
PostgreSQL stale-child interleavings. Historical unknown external effects
remain quarantined; the original SQLite v2 / PostgreSQL grant schema
requires explicit nonproduction rehearsal and production drain before
cutover. Gaoge #69 Hosted ProviderReplay, outdated SDK gitlink,
independent final audit, required PR Head CI and real external provider
billing/replay remain NO-GO gates.

## 2026-11-12 — Issue #107 parent/child physical Grant and frozen source hard-cut (beta.24 candidate)

Fourth independent review confirmed that repeated Host/Harness `Load` checks
still allowed a parent Workflow to terminate after the final status read and
before its child Agent's approval CAS or Model/Tool dispatch. It also
confirmed that missing RunRelation evidence could silently downgrade a child
to a directly approvable Agent, and that `isolatedContext` was not bound to
the frozen Agent identity. The former bug executed a real in-memory Tool
handler after parent cancellation, while subsequent Root/child state writes
looked locally valid. The previous read/check approach is removed as an
authorizing boundary; it may remain as defense-in-depth.

**Physical execution authorization now belongs to Kernel Store.** New
`kernel.Run.ParentRunID` and `kernel.CreateRequest.ParentRunID` are immutable
Kernel ancestry, not a replacement for the original relation proof.
`agent.StartRequest` and nested `workflow.StartRequest` carry this parent
source; the first-party `agent.FrozenOriginFingerprint` preserves the exact
raw frozen Workflow Effect input, including its Context-isolation/source
policy, in the persisted Agent State. `agent.MatchesFrozenOrigin` and the
original Runner reject contradictory same-ID resumes. Parent-bound Agent
approval requires an immutable `agent.Dependencies.ApprovalControlPreflight`
that the Host must implement as a **pure** verification of the original
Harness physical approval Grant. A missing verifier denies approval before
Model/Tool middleware or a Kernel physical Grant starts. No fallback to
unbound Root when the RunRelation index disappears.

**Atomic child effect protocol:** Kernel `ChildExecutionStore` has original
`BeginChildExecution`, read-only `LookupChildExecution`, validated
`MarkChildExecutionSettled` and `FinishChildExecution` ports. A child
Start/Approval/Resume holds a durable, original-ID Grant across its physical
callback, Model/Tool invocation and Host middleware. Grant admission and
all terminal mutations of the original parent and its Kernel ancestors
compete in one authoritative Store transaction. A known in-flight child
returns a typed `ErrChildExecutionBusy` no-effect rejection to the parent
Cancel, not a fabricated success; existing approved Tool work is allowed
to reach a trusted receipt. An interrupted/unknown callback keeps its Grant
durably quarantined, with **no automatic TTL release or effect replay**.

A clean-looking persisted Agent State or a public Grant ID is **not**
physical completion evidence. After the original physical callback returns
successfully, the trusted Agent validates all Model/Tool physical receipts,
mints an opaque original-Grant/revision/state proof, and atomically records
its post-callback `SettledRevision` through the Store port. The Store
verifies that proof **again under its own lock/transaction**. Only a matching
durable settlement marker permits `FinishChildExecution`. A crash between
the settlement marker and its ACK is recovered by
`agent.ReconcileChildPhysicalGrant`; a crash before the marker, a late
effect, or a returned callback error remains BLOCKED until trustworthy
manual/Host receipt reconciliation. A direct call to `Store.Mark` with a
zero or forged permit cannot retire the Grant.

**Shared-budget cancellation:** The Harness cancels the Turn budget before
the parent Kernel CAS. A `ChildGrantBusy` rejection proves no parent CAS
committed, so the original still-active Harness cancellation intent may
record one strictly structured, original-identity deferred fact and resume
the **same** cancellation after the child Tool receipt. The budget is not
restored and the request does not mint a second cancellation election.
Ordinary Host errors, damaged/duplicated proof Items, unknown Store ACKs
and remote Handoffs cannot use this deferral path.

**Persistent breaking change:** PostgreSQL adds the immutable
`agent_kernel_runs.parent_run_id` column and
`agent_kernel_child_effect_grants` table (with original
`settled_revision` for each ancestor). This requires the unpublished
schema migration via `postgres.Migrate` on a safely drained environment.
The embedded SQLite Profile Store schema hard-cuts from experimental v1 to
**v2**; opening an older database fails closed without implicit migration,
repair, table replacement or deleting existing data. Export/drain and
explicitly recreate a fresh v2 Profile before re-admitting work; keep
unreconciled old effects quarantined. There is no backwards compatibility
shim and existing parentless historical child Runs are NOT silently trusted
or reparented. Public beta.24 is still unreleased; published tags stay
immutable.

**Acceptance limits:** Conformance covers Memory, PostgreSQL (including
independent real-server connections), SQLite, nested ancestry and restart
with pending Grants. Deterministic real Hosted races test parent Cancel
after the final read and before Approval/Tool dispatch. Separate tests cover
lost settlement ACK on a new Store process, forged proofs, shared-budget
cancel retry and the original independent audit findings. The full Gaoge
#69 Hosted ProviderReplay and pinned SDK/gitlink upgrade remain separate
NO-GO gates. Full final independent audit and actual GitHub PR-head CI are
required before shipping.

## 2026-11-11 — Workflow AgentTask child ownership and approval proof (beta.24 candidate)

A `workflow.Runner` now permits local observation and Harness approval of
a Workflow `NodeAgentTask` child only when the original *static*
`workflow.StaticEffectRouter` Agent class executor implements
`workflow.LocalAgentTaskOwner`: it returns the original concrete `*agent.Runner`,
the original `runrelation.Recorder` and a pure `VerifyAgentTaskOrigin` proof
for the Host's frozen Effect input. Both pointer authorities are snapshotted
once at router construction and checked again against the live executor;
the returned Agent must observe the same Kernel. The parent must contain
one explicit AgentTask Definition node, one matching Activation/Effect, one
current Attempt and the exact deterministic child Run ID, RequestID,
Actor/tenant/thread and relation owner. A custom/dynamic executor, a foreign
recorder/Kernel, stale Attempt, remote Run or unverified origin fails closed.
Physical child cancellation normally requires the original Agent's
`OwnsKernelRuntime` fence. A Host-prepared Agent with middleware may opt in
only for a **quiescent, exact pending Tool approval**, not for a Running,
completed or unknown external effect: the Agent's new
`QuiescentApprovalCancellation` checks committed checkpoint binding and the
absence of unresolved Tool/Model dispatch, while the original static Host
executor must additionally implement
`LocalAgentTaskApprovalCancellationOwner.FencesAgentTaskApprovalThroughHarness`.
Harness then serializes cancellation against the original Turn's physical
approval Dispatch Grant; the Host's first Run middleware must check
`VerifiedSubtaskApprovalDispatch` before any approval effects, disallowing
direct `Agent.ResolveApproval` entry. The transient private grant is
deactivated after the physical callback returns; saved middleware Context
cannot authorize later replay. A missing opt-in or non-quiescent
child fails before recording a new cancellation intent, retaining an
actionable checkpoint rather than stranding the Turn. An already terminal,
immutably verified child is read for idempotent cancellation settlement
without invoking another physical Cancel; a malformed Completed result
fails closed. Parent EffectCompleted
must have a child Completed with the same receipt ID and normalized JSON
output; a finished parent with a waiting child cannot grant control.
AgentTask-only Workflow does not require a Subworkflow DefinitionRegistry.

The Harness `RunRelationSource` must be the original Workflow recorder,
and mixed Host cancellers may use the new narrowly scoped
`LocalKernelRunKindCanceller.OwnsKernelRunKind` only for original native Agent/Workflow kinds
in the same exact Kernel. This does not authorize remote A2A, Team Handoff,
other Run kinds or generic Host callbacks. Unknown post-write cancellation
outcomes remain fenced and cannot be reclassified as no-effect from a raw
Store `ErrConflict`. No blanket `OwnsKernelRuntime` relaxation was made.

The original relation recorder may not be replaced by a copied index with
coincidentally equal child IDs. No prior remote or custom Effect can become
local through this new opt-in. The existing native Subworkflow proof,
Tool approval CAS, per-child physical dispatch fences, model replay and
Session ownership are not weakened. The new Host opt-in is a source-contract
extension, not a legacy compatibility API.

There is no SQL schema or on-disk state format change. **This does not
retroactively certify old unproven AgentTask Runs**. Pending or ambiguous
historical children remain quarantined until their exact persisted parent
Effect and original static Host route can be verified. A Host must not
replay an unverified external Tool effect, silently authorize a replacement
runner, or treat a timeout as a no-effect receipt. Full Gaoge hosted cutover
remains separately gated on host integration, provider replay, media
admission, migration and reconciliation. See
[audit and contract](audits/2026-11-11-issue107-workflow-agenttask-ownership.md).

## 2026-11-12 — Issue #107 terminal-ancestry approval, physical-effect settlement and exact child origin

A confirmed local AgentTask ancestry is **read-only ownership evidence**,
not permission to introduce new Tool/Model effects when a parent Workflow has
already reached `completed`, `failed` or `cancelled`. Harness now checks
every raw Feature ancestor's current Kernel Run status before child approval,
rechecks after persisting the physical approval Dispatch Grant and before
invoking Agent middleware, and settles a denied pre-dispatch grant without
pretending physical execution occurred. The Gaoge Workflow Agent Run middleware
also checks the live parent on Start, ResolveApproval and Resume, including a
direct child continuation that bypassed a stale Harness Turn projection.
Already-terminal parents remain traversable for genuinely safe descendant
cancellation and read-only recovery.

Terminal child state is no longer sufficient to assert **physical cleanup**.
The new public `agent.TerminalPhysicalEffectsSettled` pure proof rejects a
terminal Agent with an unacknowledged Tool dispatch, active/unconsumed Model
invocation, unresolved Tool wait, external signal or deferred child execution.
The original local Workflow AgentTask verification consumes this proof before
reporting cancellation settlement; non-Workflow Handoff/Delegation and remote
A2A cleanup continue to obey their *separate* ownership protocols. A genuine
unknown physical outcome remains quarantined and requires authoritative
reconciliation; a late Kernel CAS failure is not an external no-effect receipt.

The public `(*agent.Runner).VerifyFrozenStartRequest` binds a reused child to
the *same original Agent policy* and its exact effective Model/Tool hard
limits, immutable initial transcript, frozen Tool keys, model/options,
Run/Request ID and Actor/Thread. Gaoge's `VerifyAgentTaskOrigin` checks this
proof before accepting a same-ID child, instead of re-implementing the Agent
limit/default resolution with potentially weaker Host logic. A changed Host
admission policy may intentionally quarantine a previously created child:
restore the original trusted configuration or reconcile it explicitly; do not
silently widen budgets or add a compatibility fallback.

This source-contract extension changes no persistence schema or RunState
format, does not publish a new Beta tag, and does not make Gaoge #69 ready for
cutover. Standalone consumers must compile against the same unpublished
beta.24 Runtime cohort. The Gaoge provider replay failure and production
migration gates remain independent blockers.

## 2026-11-08 — Exact-model media-input grants (beta.24 candidate)

OpenAI Responses and Anthropic Messages already supported ordered User image
and PDF URL/FileID wire blocks, but previously projected valid media for
**any** model ID without checking that the selected model actually supported
the modality. This is now denied until the trusted Host's
`model.ModelProfileSource` snapshot positively certifies the exact model's
`SupportsImageInput` and/or `SupportsPDFInput`. A missing or false grant
rejects Unary and SSE *before HTTP*, and the OpenAI native InputTokenCounter
uses the same projection/preflight. No prefix or public model list is inferred;
the existing audio, hosted-Tool and source-authorization restrictions remain.

This is a deliberate **behavior break for previously implicitly permitted
image/PDF requests**, not a new model loop or compatibility path. Model
capability certification stays Host-owned and model-specific. The positive
grant is included in the persisted selected-model HMAC fingerprint, so
adding/revoking a grant fences in-flight attempts bound to the previous
profile; restore the original certified snapshot or handle affected pending
media Runs through explicit Host quarantine/migration. False grants use
`omitempty`, keeping *pre-change text-only* fingerprints stable when
the Host has no media grants. No Kernel state, SQL schema, local Tool identity,
Provider ResponseID/Usage accounting or existing settled receipts change.

The Agent-quality report now has an optional content-free, local
`inputCountObservations.totalDurationMs/maxDurationMs` pair. It is
report-only and omitted for historical traces; this is not a dataset/profile
rotation, Provider generation time, cost or billing evidence. Two historical
real-model measurements are retained as a read-only SHA-256-anchored public
manifest, never as a replacement or upgrade of the operator-owned raw JSON.

## 2026-11-08 — Task-Agent pre-interruption failure codes (beta.24 candidate)

The task-agent benchmark Host no longer uses the catch-all
`task_did_not_reach_interruption` for new executions that terminate
before the expected committed draft interruption. It now distinguishes
an already-completed Turn with no draft, a typed Agent model failure or
invalid response, generic execution failure, cancellation, and an
inconsistent interruption receipt using fixed safe failure codes.
A committed interruption with additional error evidence fails closed: its
Host integrity mismatch cannot be masked by cancellation, timeout or
Provider classification, and mixed error joins cannot authorize recovery.
These codes are **report diagnostics**, not new Agent/Kernel execution
states or additional Provider dispatches. Existing reports retain their
historical code, sample results, task version, dataset hash and schema v1;
no compatibility rewrite or migration is performed. See
[bounded audit](audits/2026-11-08-task-preinterruption-failure-attribution.md).

## 2026-11-08 — Exact typed TokenCountRequest.Payload (beta.24 hard cut)

The optional `runtimecontext.TokenCountRequest.Payload` now contains the
exact `model.MarshalRequestForInputCount(model.Request)` bytes of the frozen
request (typed Encoder, `SetEscapeHTML(false)`, no framing newline), **not**
a generic JSON interface{} normalization of the request. Generic normalization
reorders keys inside `json.RawMessage` Tool arguments, while default
`json.Marshal` HTML-escapes `<>&` inside signed Tool arguments. Both break
byte-strict matching of those arguments with opaque signed OpenAI
reasoning/function replay. A new full Context → Router → Provider replay test
reproduced this mismatch before HTTP, and passed with the corrected projection.

Custom `TokenCounter` implementations must accept the new exact typed bytes.
The Host-owned Provider counter requires an exact typed JSON round trip,
still rejects duplicate keys, aliases, unknown fields, trailing data and
cross-provider/model requests, and still fails conservatively. **No
compatibility bridge** admits legacy generic-reordered signed payloads.
The Context noncounter/legacy byte-estimation and persisted checkpoint,
Run and SQL formats do not change. Under an enabled native counter,
the hard-byte fallback is strengthened to charge at least the larger of
generic-canonical and exact-typed serialized bytes, so normalized long
number literals cannot lower the original request's conservative bound. The OpenAI quality measurement profile rotates from
v1 to v2 and receives a new dataset hash; historical paid samples retain
their original immutable contract and results. See
[native count/opaque replay audit](audits/2026-11-08-native-count-replay-order-hardcut.md).

## 2026-11-06 — Host-owned ModelProfileSource hard cut (beta.24 candidate)

The Runtime SDK and OpenAI/Anthropic adapters no longer carry bundled
public model lists, feature guesswork or vendor capability matrices. A
model's supported reasoning effort, native Structured Outputs, omitted-effort
sampling restriction and forced-Tool restriction (OpenAI/Anthropic) are owned by the Host and loaded
through `model.ModelProfileSource`, with `model.StaticModelProfiles`
and `model.ModelProfileSourceFunc` for ordinary Go composition.
Both `openai.Config` and `anthropic.Config` replace
`StructuredOutputModels []string` and
`EffortModelLevels map[string][]string` with **one** field:
`ModelProfiles model.ModelProfileSource`. The two old config fields
and the embedded exact-model/dated-snapshot allowlists have been
**deleted**, not bridged.

The adapter snapshots its source exactly once at construction, validates
bounded exact IDs and the protocol's effort vocabulary, and clones the
profile. A missing profile reports no verified effort or strict schema
capability. The earlier `DisallowSamplingWhenEffortOmitted` and
`DisallowForcedToolChoice` negative flags are now removed in favor of
**positive, default-deny** `SupportsSamplingWhenEffortOmitted` and
`SupportsForcedToolChoice`: absent or false denies optional advanced
feature usage (for both Unary and SSE) before physical HTTP. Explicit
OpenAI `effort=none` with certified support may still sample. The adapter
neither inserts an inferred effort nor silently drops a caller's option. The Host remains responsible for
external catalog authentication, accuracy and freshness.

**Persistence-breaking:** The persisted Provider HMAC now has a
per-request **selected model** scope. Even a Host with no configured
model profiles receives a new fingerprint; old beta.24 pending
ModelInvocations **cannot resume under the new adapter** and fail closed
with `ErrProviderBindingMismatch`. They require an explicit Host
migration/restart policy, not an SDK compatibility bridge. After this
hard cut, a new catalog record for an unrelated model does not revoke
the already-frozen selected model; changing its own profile, credential,
transport or Host binding does. No Kernel or Harness storage schema
change, duplicate ModelInvocation loop or automatic catalog network
request is introduced.

The task-agent baseline example now distinguishes the user's requested
effort from separately Host-certified capability. The existing schema opt-in
only permits a probe; it does not certify effort or mandatory Tool support.
Operators may load an independent catalog via `GAOGE_MODEL_PROFILES_FILE`
(Host environment, not the user's stdin). Without a verified positive
mandatory-Tool grant the baseline refuses before the paid preflight.
Neither a public-looking model ID nor a mutable global cache grants
implicit capabilities. See [external profile contract](provider-adapters.md)
and [verification](audits/2026-11-06-host-owned-model-capabilities.md).

## 2026-11-06 — Final Harness Store TCB and owner contract decision (beta.24 candidate)

Repeated independent audits found ever-stronger custom Store fault injections:
first-read Actor mismatch, persistent GetSession owner substitution, and
coordinated re-hashing of root Invocation Input together with Session Actor.
The final case disclosed bounded Turn/Timeline data **only when a privileged
custom Store intentionally fabricates both original owners**. Comparing two
records returned by that same compromised Store cannot authenticate either.

**ADR 0017 accepts Harness Store as trusted execution-integrity state**, not
an untrusted provider response. The Host must authenticate Actor and
tenant-scope HostThread; Memory/PostgreSQL Harness Stores must atomically
reject rebinding Session ID/HostThread/Actor, Turn owner and original root
Invocation Input/Hash even when callers recompute a normal hash. Database
connections and backups must not be controlled by untrusted tenants.
Untrusted third-party Store adapters are not supported without independent
authentication; a complete Store compromise is an explicit residual risk,
not an unbounded new SessionClient P1.

A shared seeded owner-integrity conformance matrix now covers Memory and
SQL-compatible Store, with a separate real PostgreSQL two-connection suite.
**No runtime protocol, SQL schema version, Session field, Token signer,
compatibility bridge or extra per-read Kernel lookup was introduced.**
This is a clarification/hardening of the privileged Store contract, not a
change to Provider ResponseID, Tool/Model invocation or billing semantics.
See [ADR 0017](adr/0017-trusted-harness-store-and-frozen-owner.md).

## 2026-11-06 — SessionClient frozen owner read/resume hard cut (beta.24 candidate)

Before this correction, `SessionClient.authorizedTurnID` verified the
first Store-provided Session Actor but returned only a Turn ID. Later
`Runner.Load`, bounded state/Timeline reads, `Refresh`, and `ResumeTurn`
re-read Store identity without retaining the *Host caller's* actor. An
inconsistent Store that spoofed the first Session read could disclose
another Actor's committed result or enter its pending physical Agent
ModelInvocation on a later genuine Session read.

The Session facade now requires an original, hash-validated **root Agent
Invocation Actor/Thread** matching the Host caller before reading or
continuing a Turn. Its ID is derived from the existing stable Session
Turn/Request identity and loaded by indexed `GetInvocation`, avoiding a
new unbounded child-Invocation scan for `LoadState`. Returned full snapshots are independently checked
against that caller, bounded state checks the returned Session owner, and
Timeline rechecks the frozen owner after the Item read. Session-scoped
`Refresh` checks the actual reloaded root owner **before** any repair writes.
Session-scoped `Resume` additionally passes the expected Actor/Thread to the same native
`Runner.ResumeTurn` implementation and compares them with the actual
root/Session/**Kernel Run** owner before physical Agent execution. The
direct, Host-authorized `Runner.ResumeTurn` API remains unchanged; there
is no second continuation algorithm or durable authority.

Behavioral hard cut: a Session facade read of an `accepted` Turn with **no
verifiable original root Invocation** now returns `ErrConflict`, rather
than inferring owner from a mutable Session Store response. The Host can
retry the original admission or use an explicitly authorized direct
Runner API. `Prompt` retains the Host's responsibility to authenticate
the transcript source. Regular bounded `LoadState` still does not query
Kernel state, and Custom Stores must maintain the original immutable
Invocation input as required by their contract. No new SQL DDL, persisted
schema, compatibility bridge or Kernel status was added.

The Anthropic exact-model effort table also includes verified public
`claude-mythos-preview` with `low/medium/high/max`, but no `xhigh`.
Both Unary and SSE check exact effort and reject unsupported options
before HTTP. See
[follow-up remediation](audits/2026-11-06-session-owner-followup-remediation.md).

## 2026-11-05 — Independent P1/P2 correction for effort and frozen options (beta.24 candidate)

An optional `BindingSpec.EffortModelLevels` field was incorrectly included
as JSON `null` in the Provider HMAC even when the Host had not configured
it. That would have changed **every** previous OpenAI/Anthropic binding
fingerprint, blocking pending named ModelInvocations with
`ErrProviderBindingMismatch`. The empty/unconfigured field is now omitted
from HMAC serialization, reproducing the previous input byte-for-byte;
nonempty certifications still rotate the identity. Both named adapters
have cross-restart pending-invocation regression tests using the original
legacy fingerprint layout. No binding-match bypass or old/new fallback.

Harness `SealConfigSnapshot` now rejects duplicate/fold-equivalent JSON
keys (including nested fields) **before** canonicalization of top-level
and Role ModelOptions. Provider and Harness reuse the same Core uniqueness
validator. The standalone baseline stdin refuses null/empty
`reasoningEffort`, case-folded aliases and unknown keys before any model
call; an *omitted* optional field and valid historical reports remain
supported. Previously accepted ambiguous inputs now fail closed rather
than being guessed/reinterpreted.

OpenAI and Anthropic adaptors reject incompatible reasoning/sampling
combinations and Host attempts to override known public-model capability
tables. OpenAI permits supported explicit `none` plus sampling; a known
non-`none` default (or explicit non-`none`) may not carry `temperature` or
`top_p`. Claude adaptive-thinking effort similarly cannot be combined
with sampling, and documented newer models reject sampling even when
effort is omitted. Unary/SSE both gate before physical dispatch, retaining
the original request content and error classification. No persisted schema,
new Kernel status, additional execution authority, router or compatibility
protocol is introduced. See
[remediation audit](audits/2026-11-05-three-part-agent-independent-remediation.md).

## 2026-11-05 — Exact-model reasoning effort projection (beta.24 candidate)

The optional `ModelOptions.reasoning.effort` value is now admitted only
when the concrete OpenAI/Anthropic adapter reports exact-model support.
OpenAI projects it to Responses `reasoning.effort`; Anthropic projects
it to Messages `output_config.effort`, without overriding a strict schema
format. Unknown models and unsupported levels fail before any external
effect; private/gateway support requires explicit per-ID
`Config.EffortModelLevels` certification frozen in the nonsecret
Provider binding fingerprint. The options parser now rejects ambiguous
duplicate/folded JSON keys. Existing omitted effort keeps its original
wire behavior. This adds one optional model capability field and one
adapter configuration field; no persisted Run/Turn schema version,
compatibility bridge, Kernel status or intent router is introduced.
Existing frozen pending ModelInvocations remain immutable.

## 2026-11-05 — Shared top-level Start and Refresh preserve unknown physical effects (beta.24 candidate)

The hard-cut top-level Agent, Team, GroupChat and Workflow Start and retry
result settlement no longer interprets an empty physical Run response plus a
Kernel conflict as successful cancellation merely because an unrelated same-ID
Kernel Run is already terminal. **Unresolved physical dispatch grants must
remain outcome-unknown** and cannot be terminalized by ordinary Refresh,
replay or other read-side projection. Only first-attempt Agent cancellation
with a verified pre-dispatch conflict and no pending unknown-effect dispatch
retains the existing narrowly scoped idempotent reconciliation. This is an
intentional fail-closed behavioral contract correction; `ErrExecutionOutcomeUnknown`
can now be returned instead of a false `nil` success for such abnormal
custom Feature outcomes. No API, Schema, Kernel status, legacy bridge or
prerelease version increment. See [the PR #89 hard-cut audit](audits/2026-11-05-pr89-top-level-unknown-effect-hardcut.md).

## 2026-11-04 — Protective cancel requires frozen Invocation authority, not OutputRefs (beta.24 candidate)

Root and Child protective cancellation now use one private frozen execution
identity validator that ignores Host-visible `OutputRefs` while enforcing the
Invocation ID/Turn, original frozen Input+InputHash, capability/version,
execution class, Attempt and physical Run ID. Both durable indexed records
(`GetInvocation` and `GetInvocationByExecutionRefID`) must agree before a
cancellation intent can be claimed; a mutated Attempt or substituted Run
cannot authorize cancellation of the wrong execution. Kernel/RunRelation
ownership, native/external physical CAS and unknown-outcome fences remain
mandatory. Invalid OutputRefs can still fail the final Host projection **after**
a proven physical stop; an error in that projection cannot imply no effect.

This corrects a pre-stable P1 behavior regression in cancellation availability
without changing public APIs, persisted fields, Kernel status or adding a
compatibility fallback. See the [independent repair evidence](audits/2026-11-04-harness-protective-invocation-authority.md).

## 2026-11-04 — Protective cancel does not depend on Config/Session presentation reads (beta.24 candidate)

`Cancel` and `CancelInvocation` use an operation-specific, immutable Turn
identity proof. A previously admitted Run can be stopped even when its
Config or Session read is temporarily unavailable; the exact Turn and
Invocation owner, durable cancellation fence and original physical Kernel
Run/RunRelation checks still apply. Other operations continue to use the
full frozen Session/Config association before execution or Host display.
A physical stop may succeed even when the final Snapshot projection returns
an error; this is not evidence of no effect or authority to retry the stop
without checking the durable control receipt.

The deterministic Host Session and Turn ID namespace is limited to exact
`hs_` or `ht_` plus **24 lowercase hexadecimal digits**. Existing standalone
Store-defined IDs with similar noncanonical prefixes are no longer
incorrectly treated as Host-derived hashes. No new persisted authority,
Store schema, public API, legacy bridge, or prerelease version increment.
See [the read-safety repair](audits/2026-11-04-harness-protective-cancel-and-id-grammar.md).

## 2026-11-04 — Harness Session/Turn Store reads require original owner proof (beta.24 candidate)

All Harness read-side `GetSession` and `GetTurn` consumption now validates
that a returned object has exactly the requested Store identity and a valid
lifecycle/shape. Deterministic Host `hs_` / `ht_` identities must also match
recomputed `SessionID(HostThread)` and `TurnID(SessionID, HostTurn)`;
Host-derived Turns prove their Session and sealed Config association before
any physical recovery, cancellation, approval or output projection. A foreign
persisted Session/Turn or a same-ID Turn retargeted to another Session/Config
returns `ErrConflict` without exposing the foreign tenant or continuing an
effect. Existing standalone Store-defined IDs (outside Host-derived identity
format) retain exact key validation and do not claim Host-derived proof.

This is a hard cut in the unreleased Beta contract, not a compatibility
bridge: inconsistent legacy Store records may fail read/reconciliation until
Host/operator repair. No new database schema, Kernel lifecycle status,
execution router or public SDK method. See the [I1 authority audit](audits/2026-11-04-harness-read-authority-hardcut.md).

## 2026-11-04 — Harness Config and Invocation must prove sealed execution authority (beta.24 candidate)

The pre-stable Harness no longer trusts a persisted Config's claimed
`ContentHash` or ID without recomputing them from the canonical payload.
All Harness reads (including Context, role/capability projection, Budget,
Approval, retries and Session/Turn materialization) use one validated Config
boundary. JSON roundtrip differences that canonicalize without changing the
seal are accepted only after normalization; an actual Model, Tool, instruction
or `AdmissionHash` change with a stale seal returns `ErrConflict`.

Every `CreateInvocation` result must also prove its original frozen owner,
input hash, Run/ExecutionRefID and Attempt, and the canonical indexed Store
record must agree before an Item or physical Feature dispatch. Top-level,
child and Handoff starts share this boundary. A poisoned or incomplete old
Beta record now fails closed until explicit Host reconciliation/quarantine.
No compatibility alias, alternate executor, Store schema, model replay format,
Kernel status or version bump is added. The existing Store CAS guarantees are
still required. See the [I2/I3 convergence evidence](audits/2026-11-04-harness-sealed-authority-convergence.md).

## 2026-11-04 — Context Run must prove durable Turn ownership (beta.24 candidate)

`NewContextRunMiddleware` no longer accepts a process-local `ContextWindowBinding`
as sufficient proof that the current Agent Run owns its Turn or writable
Context checkpoint. A RunID must resolve to its persisted Harness Invocation
or proven parent relation before any owner/read-only Context is rehydrated.
An inherited binding for another Turn is discarded; descendant Runs cannot
borrow a parent's `owner` access. A nonexistent or unresolvable Run does not
inherit any caller checkpoint, and an actual Turn without a durable checkpoint
clears stale Context. Explicit same-Turn `read_only` scope remains narrowed.
Handoff Specialists **and all their relation-indexed descendants** remain
excluded from Supervisor Context even when the original Go context was
passed to them or a nested child is resumed with a new Go context. A transient
Invocation owner-index read failure must propagate instead of allowing the
same Specialist to be treated as an ordinary read-only child. A returned
RunRelation must have the exact requested `ChildRunID` and a nonblank,
non-padded, non-self parent RunID; contradictory records fail with
`ErrConflict` before any unrelated Turn can be loaded.

**Context isolation is one proof, not two potentially inconsistent reads.**
The Context Middleware now selects the durable Turn and Handoff ancestry
from a single traversal, reading each RunRelation key at most once. A
relation that becomes visible between independent ownership checks can no
longer expose a Supervisor checkpoint without rechecking the Specialist
boundary. The optional `harness.read_context_artifact` Handler enforces the
same proof: an isolated Handoff Specialist or descendant cannot fetch the
Supervisor's archived Context even with an exact artifact ID and explicit
Host-provided Tool registration. Such requests return `ErrConflict`, not
archived bytes. Ordinary authorized Root and read-only non-Handoff child
reads are unchanged. No new Context schema, Kernel state or compatibility
bridge is introduced.

**Cached Context and frozen Invocation integrity:** a same-Turn process
Checkpoint is reused only when its actual content passes `ValidCheckpoint`
and its scope and durable reference match; otherwise the current Turn head
is reloaded from the Store. Matching header metadata alone cannot authorize
modified transcript bytes. Each persisted Invocation returned as Context
ownership evidence must satisfy `validInvocation`, including the original
InputHash and lifecycle invariants. Corrupt Handoff payloads fail with
`ErrConflict` rather than being treated as ordinary children of a Supervisor.
The final read-side integrity audit also requires full content-hash
validation when a Checkpoint is loaded from the Store (not only for a cached
copy), and rejects an Invocation that has a nonempty `InputHash` without
its Input or a child Agent Invocation with its frozen Input entirely absent.
Relations used to grant Context must pass the full existing `runrelation.Prepare`
contract (valid Kind, nonempty OwnerNodeID and timestamp, canonical identity),
not just match ChildRunID and parent ID. Inconsistent Store results fail with
`ErrConflict` before any downstream Agent or Artifact read. This deliberately
tightens pre-stable behavior without a new persisted status, database migration
or legacy fallback.

**One authority boundary for Context, Artifact and Budget:** an independent
post-fix audit found that the earlier separate budget resolver could accept an
unverified Invocation-to-Turn mapping and misattribute a physical Run's charge;
Context could accept a mismatched Turn returned by the Store. Both now consume
one ancestry/ownership proof. Indexed Invocations are cross-checked against
their canonical immutable records, and returned Turns must match the requested
identity and existing Turn invariants. For Handoff descendants, Context and
Artifact remain isolated while legitimate Supervisor shared-budget ancestry
remains active. The exact requested Artifact ID and `ValidArtifact` content
hash are checked before exposing bytes. `WithoutContextWindow` is a sticky
exclusion at hydration and Context getter boundaries, even after an internal
process-local rebind. Contradictory results fail closed; this introduces no
schema, status, compatibility bridge or additional public API.

This intentionally drops an unsafe pre-stable implicit binding fallback.
Hosts that need standalone Agent prefix injection should supply explicit
pre-intent materialization; they cannot rely on a stale Harness binding for
a different physical Run. No SQL DDL, Kernel schema, compatibility bridge
or new persisted Context field is introduced. See the
[Context Run owner audit](audits/2026-11-04-context-run-owner-provenance.md).

## 2026-11-04 — Immutable named Provider completion authority (PR #87)

Named Provider middleware must preserve the original physical response ID,
Usage and completion outcome. A valid-to-valid ID replacement or in-place
Usage change now fails closed, as does promoting a rejected/failed call to
success or fabricating one without calling the Provider. Further rejection of
a valid successful response remains supported. Trusted accounting replay must
register its verified settled receipt through `ReplayModelResponseAuthority`;
ordinary `ValidateModelResponseAuthority` only validates an existing source.
The new replay API requires trusted Host validation of the reservation,
original RequestHash and receipt; it is not a malicious-plugin sandbox.
Duplicate completed/consumed physical IDs under the same Provider/binding
now fail restored-state validation. Rejected streams cannot repair missing
final receipts from partial Usage events. No schema migration, compatibility
bridge or change to unnamed local models. See the
[completion-authority audit](audits/2026-11-04-pr87-completion-authority.md).

## 2026-11-03 — Exact physical ID required for successful named Provider completions (PR #87 P1)

A named external Provider binding must return a **nonempty, exact** physical
`ResponseID` for every accepted successful completion, not only for typed
post-generation rejections. Previously empty/padded IDs were consumed and
could authorize local Tools without a stable deduplication identity.
Streaming terminal IDs must retain their original bytes, agree across
successive events, and match a nonempty final Provider response ID; a
mismatch fails closed before any Tool execution or durable receipt.
Middleware cannot erase/normalize an otherwise valid ID after the Provider
callback; even a StreamingClient ignoring sink errors cannot erase a
contradictory SSE ID. Completed/consumed persisted named-Provider receipts
are subject to the same exact-ID check on recovery; unsafe legacy Beta
receipts now fail state validation rather than being grandfathered.
This changes the contract for custom named Provider adapters that previously
omitted IDs. Unnamed local Model clients keep optional IDs.
No persistence migration, protocol version bump, compatibility bridge or
legacy fallback. See the
[successful completion identity audit](audits/2026-11-03-pr87-named-provider-success-identity.md).

## 2026-11-02 — Provider forced Tool result must be proved (beta.24 candidate)

**OpenAI physical output_text payload hard cut (PR #87 independent audit):**
A `message.content` part of type `output_text` must contain an actual JSON
string `text` field. Previously an explicitly null or absent `text` could
become an empty Go string and be silently ignored when a sibling contained
valid text. With a valid sibling `function_call` this incorrectly authorized
local Tool execution (unary and SSE) and a successful terminal stream receipt.
Now the entire completed response is rejected before a local Tool is exposed,
with only a trustworthy original ResponseID/Usage returned as a sanitized
`model.post_generation_failed` receipt; missing/invalid Usage still fails
closed without an invented bill. A forged persisted replay with such a part
also fails before continuation HTTP. This **does not change** the established
legacy behavior for omitted or explicit-null `message.phase`; no Store/Kernel
migration, replay format bump, Host fallback or compatibility bridge.

**OpenAI persisted Tool replay status hard cut (PR #87 independent audit):**
Previously the normal completed response decoder rejected explicitly
unfinished `function_call.status`, but the stateless persisted replay path
validated Tool identity/arguments without the same completion-status check.
A replayed Tool item must now have either no physical `status` field (legacy)
or exactly `"completed"`. Explicit `in_progress`, `incomplete`, `failed`,
null, empty, unknown or incorrectly typed statuses fail before sending another
Provider request. Signed/encrypted reasoning and the original Agent transcript
are not used to repair contradictory Tool status. No replay format change,
Kernel/Store migration, Host shim or fallback is introduced.

**OpenAI SSE added-item physical identity hard cut (PR #87 follow-up P1):**
When `response.output_item.added` is observed, its original output index,
item type and ID, local function `call_id`/name or assistant message role
must agree with the same item in `response.completed`. Duplicate added
frames, a missing item identity, or an added frame after the same item's
`response.output_item.done` now fail as malformed protocol **before**
Tool execution, replay, or a completed ResponseID/Usage receipt.
An omitted legacy or `in_progress` added-item status is not completion
evidence: arguments, text and encrypted reasoning may still evolve.
Explicit incomplete, failed, null, empty, unknown or wrong-type statuses
now fail as protocol errors. An explicitly `completed` added item instead
fixes its full terminal payload, which must agree with later done/final
evidence; matching subsequent done events remain valid. This closes local
Tool execution and payload-substitution gaps described in the
[added-item status audit](audits/2026-11-03-pr87-openai-added-item-status.md).
Final-only and done-only gateway streams remain supported. No Kernel/Store schema, replay format, compatibility bridge or
new Hosted Tool authority is introduced.

**Agent rejected-completion receipt proof and payload isolation hard cut
(PR #87 P1/P2):** A typed `model.ResponseRejectedError` and Usage do not
by themselves establish a **named Provider's** paid completion when its
original `ResponseID` is absent or would be changed by whitespace
normalization. Such a reply fails without a completed/billed
ModelInvocation. For valid known rejected completions, Agent persists
only original ResponseID and cloned Usage, never rejected Content,
local/hosted ToolCalls, ProviderReplay, citations, artifacts or other
payload fields. The former Agent code durably persisted untrusted
rejected Tools and text supplied by custom Providers/middleware;
pre-stable fail-closed enforcement now matches Provider adapter semantics.
Unnamed local Models retain their original optional ID contract.
No Kernel/Store schema, migration, new replay version or legacy bridge.
See [independent audit](audits/2026-11-03-pr87-rejected-receipt-agent-authority.md).

**Repeated physical Provider completion ID hard cut (PR #87 independent P1):**
A named Provider's `ProviderResponseID` is a physical completion identity,
not a reusable label. Agent now rejects any successful or known-billed
rejection whose physical ID was already persisted by a different
completed/consumed ModelInvocation in the **same Run** under the same
Provider and `BindingFingerprint`. Previously two independent SSE
replies with the same physical ID but distinct Tool Call IDs could execute
a local Tool twice; a second rejected reply could also charge duplicate
Usage. A duplicate is a permanent invalid Model response, not a second
completed/billable receipt, Tool authorization, or retry fallback.
Recovery retries of the **same** pending invocation remain valid; a
changed Host binding, separate named Provider, or unverified local Model
does not collide. No SQL/Kernel schema, HTTP Provider contract, global ID
index, compatibility shim or legacy ID rewrite. Existing synthetic
Provider fixtures that returned the same physical ID for distinct
invocations are corrected to derive it from stable `InvocationID`.
See [independent audit](audits/2026-11-03-pr87-provider-response-id-reuse-guard.md).

**OpenAI completed response contradictory terminal evidence hard cut
(PR #87 independent P1):** OpenAI Responses `status=completed` must
not coexist with non-null `error` or `incomplete_details`. Those fields
declare failure or truncation and cannot be discarded while the completed
envelope's local Tools, Usage and response ID are accepted. Both Unary
and SSE previously executed a real registered local Tool in isolated
Agent/Kernel tests on an unchanged contradictory original Head. Both
fields must now be absent or literal JSON `null`; any non-null value
fails closed without Tool, replay or completed billing receipt, even
if `status` claims completion. No field synthesis, fallback, migration,
retry-policy or Host/Agent/Kernel change. See
[independent audit](audits/2026-11-03-pr87-openai-terminal-evidence-contradiction.md).

**Anthropic post-rejection SSE delta framing hard cut (PR #87 P1):**
A previously unsupported content block may be drained for verified final
Usage, but does not suspend the transport protocol. Known active block
types still require matching deltas, including text, Tool JSON and
Thinking/signature sequencing. Even after a rich-text rejection, a later
Tool JSON delta may not replace nonempty physical input. The previous
behavior falsely completed and billed an untrustworthy second
ModelInvocation when its delta frames contradicted the physical owner.
Malformed streams now return a protocol error **without** a completed
ResponseID/Usage receipt; valid well-framed but unsupported content can
still settle only its verified paid rejection. Public Agent/Kernel
read-only original-Head RED and corrected-source GREEN tests cover this.
No Host/Agent/Kernel change, migration or fallback is introduced.
See [independent audit](audits/2026-11-03-pr87-anthropic-sse-rejected-delta-framing.md).

`model.Request.RequireToolCall` now requires an actual decoded local
`ToolCall` on successful final OpenAI Responses and Anthropic Messages
responses, including SSE. Merely sending `tool_choice=required` or
`tool_choice={"type":"any"}` does not prove a gateway obeyed it. A
provider reply containing only ordinary text is now rejected (matching
`ErrUnsupported`); streaming does not emit a final `ResponseID`/usage
**success event** for that reply. If the provider supplied trustworthy
cumulative Usage on a complete response, the adapter returns the original
`ResponseID` and Usage **with** a `model.ResponseRejectedError` classified
`model.post_generation_failed`, allowing Agent to durably complete/consume
that exact billed ModelInvocation once. Missing, incomplete, invalid or
overflowing Usage cannot establish known completion: only plain
`ErrUnsupported` and an empty Response are returned, with no invented
usage/terminal receipt. An explicit safety refusal remains a
`Response.Refused` result, not a synthetic Tool call, while normal
non-forced text and valid local Tool calls remain unchanged. For OpenAI
phased responses, `Response.Refused=true` still records a refusal from
**any** message, including commentary, but only a refusal-only selected
`final_answer` qualifies for the mandatory Tool exception. A commentary
refusal followed by ordinary final text, or mixed refusal and ordinary
final text, is now rejected; for unphased legacy output only the final
message may prove the exception. The final refusal must also have
**assistant** ownership and a **completed** message status, when these
fields are explicitly present. Non-assistant roles, unfinished statuses
and explicit null/empty values cannot provide the mandatory Tool exception;
omitted fields retain the original legacy interpretation. This closes the
additional P1 where a foreign-role or unfinished message could authorize
a Tool-free completion by borrowing the global refusal flag.

**OpenAI function_call execution hard cut:** Even if the enclosing Responses
object is `completed`, any local function item explicitly marked
`in_progress`, `incomplete`, null/empty or otherwise not `completed`
invalidates the entire candidate Tool execution, for both mandatory and
optional Tool calls. Genuinely omitted item status continues to follow the
existing legacy contract. The adapter returns no executable ToolCalls, no
Tool arguments or replay and emits no terminal SSE success. When the outer
response completed with trustworthy Usage, it preserves only the completed
ResponseID/Usage and typed `model.post_generation_failed` rejection for
single consumption/billing. The check runs before parsing potentially
unfinished JSON arguments. Hosts must not rely on a completed envelope as
proof that every physical Tool item is executable.

**Completed but malformed Tool item accounting correction (PR #87):**
An explicit `status=completed` does not certify an item's arguments, name,
CallID as executable. When the enclosing OpenAI response or final
Anthropic message is independently completed and its cumulative Usage valid,
post-completion **Tool-item** validation failures now retain only the original
ResponseID/Usage as `model.post_generation_failed` rejected evidence. This
includes completed function calls with malformed JSON and malformed Anthropic
Tool blocks reconstructed after final SSE Usage. Agent consumes exactly one
billed invocation without Tool side effects or terminal SSE success. Missing
or unverified final Usage, truncated responses and pre-completion stream errors
remain fail-closed without a fabricated receipt. The subsequent independent
mixed-output P1 correction also treats a completed OpenAI response with a
valid physical Tool item plus contradictory final/refusal message, unsupported
sibling item or unencodable replay as a rejected paid completion. No partial
Tool batch, content, replay or SSE terminal success can escape; a verified
ResponseID/Usage is consumed once. Missing encrypted reasoning replay and
**optional** unsupported output without a physical Tool retain their original
Provider failure classifications. For a **mandatory** Tool request, even
unsupported text-only output is a known paid rejection after verified outer
completion/Usage: its original ResponseID/Usage are consumed exactly once.
No Tool-free text, refusal flag or phase replay is stored on a rejected
mandatory-Tool completion, including otherwise-valid plain text. Missing
final Usage, incomplete envelopes and malformed SSE framing still cannot
mint a receipt. A subsequent Anthropic SSE phase hard cut prevents Tool
blocks from appearing after the first `message_delta`, enforces sequential
non-overlapping content indices and an explicit final stop reason, and
rejects conflicting stop reasons or decreasing cumulative output Usage.
Multiple consistent cumulative `message_delta` events remain supported.
Invalid event order must never mint a local Tool intent, completion receipt
or successful terminal event. A subsequent **outer response authority** P1
hard cut now requires OpenAI `object="response"` and Anthropic
`type="message", role="assistant"` on completed unary/SSE replies,
with Anthropic SSE identity proven at `message_start`. Previously, a
non-assistant Anthropic envelope or non-Responses OpenAI resource carrying
otherwise valid Tool output could authorize executable local Tool calls.
Omitted, null, malformed or foreign owner fields now fail closed with no
Tool, replay or completed billing receipt. The old ownerless fixture shape
was updated to the real provider protocol; no compatibility bridge remains.

**Anthropic SSE initial content authority hard cut:** The initial
`message_start.message.content` is only an empty not-yet-generated collection.
Previously the adapter silently cleared a nonempty initial Tool/text array
(or explicit null), allowing later `content_block_*` events to substitute
a different executable local Tool and mint terminal billing evidence. The
adapter now accepts genuinely omitted content or an explicit empty `[]`,
but rejects nonempty arrays, `null` and other shapes as **unverified SSE
framing**, with zero Tool effects and no invented completed Usage receipt.
Public Agent→HTTP SSE→Kernel Store regression tests prove the original code
executed a real Tool Handler and the corrected code never does. No new
Host route, retry, persistence schema or compatibility fallback is added.

**Anthropic SSE Tool input delta substitution hard cut:** An otherwise
well-formed stream could previously supply `tool_use.input={"x":1}` in
`content_block_start`, then send `input_json_delta.partial_json={"x":2}`;
the final block-stop handler silently replaced the first physical argument
value with the second and authorized a local Tool. The reconstructed Tool
input now requires the initial `input` to be an empty JSON object **if any
nonempty Tool JSON delta was received**. A populated initial object or
`null` with later fragments fails as an untrusted SSE framing conflict;
no Tool executes, no replay is saved and no verified completed billing
receipt is fabricated. Legitimate `{}` plus streamed JSON and complete
initial input **without** deltas continue to work. Tests independently
reproduce real Agent→SSE→Kernel Tool effects on the original PR Head and
prove zero effects after repair. No schema/Host/Kernel change or fallback.

**OpenAI output-message hard cut:** even with a valid `object=response` and a
completed physical `function_call`, a sibling `message` (phased or unphased)
whose explicit `role` is not `assistant`, or whose explicit `status` is not
`completed`, now invalidates the whole Tool batch. Null, empty and malformed
values also reject. Only genuinely omitted legacy fields remain supported.
An independently completed response with verifiable Usage preserves only a
sanitized ID/Usage rejected receipt; no Tool handler, text, replay or terminal
SSE success can escape.

**Physical Tool Call ID identity hard cut:** OpenAI `function_call.call_id` and
Anthropic `tool_use.id` must be nonempty and identical before/after
`strings.TrimSpace`. Previously a whitespace-only ID reached Agent, which
replaced it with a locally generated ID; leading/trailing whitespace also
changed the physical Tool identity during Agent queuing. Both cases could
actually execute a Tool despite the absence of an authorized stable Provider
Call ID. Both unary and SSE adapters now reject these physical IDs before
Tool authorization, including during stateless replay. Completed responses
with independently verified final Usage retain only the original ID/Usage as
a typed paid rejection; missing/invalid Usage remains unreceipted. No
retry/status/SQL schema, Host route or compatibility bridge is added.

**Physical completed Provider response ID hard cut:** OpenAI Responses
`response.id` and Anthropic Messages `message.id` must be nonempty and
identical before/after `strings.TrimSpace`. Previously a gateway could
supply a padded OpenAI ID or a blank/padded Anthropic ID with a valid local
Tool item and final Usage. Agent persisted a normalized/empty response ID
while the Provider still authorized the local Tool. Both Unary and SSE now
reject invalid physical completion identity **before** building an executable
ToolCall, provider replay or final billing receipt. Even verified Usage does
not certify a completion whose physical identity is untrustworthy. Valid
unchanged IDs are supported; no automatic ID repair, Host/Kernel change,
SQL schema migration or compatibility bridge is introduced. Public Agent→
Provider SSE→Kernel tests prove a real local Handler executed under the old
code and zero effects after repair.

**Physical Tool argument JSON root hard cut (PR #87 follow-up P1):**
OpenAI `function_call.arguments` decodes from its string into a JSON
**object**; Anthropic `tool_use.input` must likewise be an object.
A permissive registered local JSON Schema (for example `{}`) cannot
override the Provider's physical function-argument wire contract.
Previously arrays, `null` and boolean values were valid JSON and reached
real Agent local Tool execution in both Unary and SSE. Shared Provider
validation now enforces the root shape at completed Tool decoding, SSE
item/block proof, replay validation and outbound Tool history. Unsupported
roots never authorize a Tool or successful terminal event; verified
completed Usage survives only as a minimal paid rejection receipt.
Initial Anthropic `input:null` combined with a conflicting later
`input_json_delta` remains a protocol/framing failure with no fabricated
completed receipt. Real object input and nested objects remain supported;
no legacy coercion of nonobject JSON, Host/Agent/Kernel change, migration or
replay schema version bump. Public Agent→SSE→Kernel tests reproduce actual
Tool Handler side effects on original Head and prove zero after repair.
See [independent P1 audit](audits/2026-11-03-pr87-tool-argument-root-hardcut.md).

**OpenAI SSE completed output-item consistency hard cut:** Previously,
`response.output_item.done` for a local `function_call` or assistant `message`
was ignored, allowing a gateway's subsequent `response.completed` to replace
an incomplete Tool item, change its ID/name/arguments, move its index or
reuse its position as a different output type while returning executable
Tools and a successful SSE completion. Observed done items now reconcile
against their final physical output entry, including any explicit completed
status. Duplicates, missing/wrong indices, unknown item types and mismatches
fail closed without a Tool, ProviderReplay, completed billing receipt or
terminal SSE success. A final-only completed response and legitimately omitted
`completed` item status on Tool/Message remain accepted. Existing Reasoning
encrypted replay requirements remain unchanged. No retry, migration, Host
router or compatibility shim is introduced.

**OpenAI reasoning item status hard cut:** The final `response.completed`
status and nonempty `reasoning.encrypted_content` do not certify that a
physical `reasoning` output item is complete. Previously a final reasoning
item carrying an explicit `status=in_progress`, `incomplete`, null or other
invalid status could accompany a completed local `function_call` and execute
the Tool. Physical `reasoning.status` is now checked in shared output
projection: when present it must equal `completed`. Only genuinely omitted
legacy status is allowed. A trustworthy outer completion and final cumulative
Usage with a physical Tool retain only the sanitized ID/Usage as a typed
post-generation rejection; no Tool, text, encrypted replay or terminal SSE
success can escape. The contract also applies to replay validation. No new
schema, retry, Host route or compatibility bridge is added.

**Provider JSON duplicate-member hard cut:** OpenAI Responses and Anthropic
Messages previously accepted conflicting JSON object fields because standard
Go unmarshalling silently retained the final value. A foreign `object`/`role`,
incomplete/foreign status, Tool ID/name or altered Usage could be overwritten
by a second same-named member and still authorize a local Tool. Unary bodies
and SSE JSON event frames now reject **all duplicate object keys**, including
nested and Unicode escape-equivalent names, before authority decoding. A
contradictory response is a protocol failure, not a trustworthy completed
billing receipt: no Tool, replay or terminal SSE success is certified.
Legitimate nonduplicate JSON, member reuse in different objects and OpenAI's
terminal `[DONE]` remain supported. No Host route, schema, retry policy,
provider fallback or compatibility rewrite is added.

**Double-encoded Tool arguments uniqueness hard cut:** Strict outer JSON/SSE
frame validation alone does not inspect strings containing another JSON
value. Previously OpenAI `function_call.arguments` containing
`{"x":1,"x":2}` and Anthropic SSE `input_json_delta.partial_json`
reconstructing a repeated-key `tool_use.input` could still authorize a
local Tool Handler. OpenAI now checks decoded argument JSON during physical
function-item verification, output projection and SSE done-item validation.
Anthropic validates the reconstructed Tool input in its existing content
block parser, also protecting stateless replay. Duplicate keys at any depth,
including escaped aliases, reject the Tool; completed responses with verified
final Usage retain only a sanitized `model.post_generation_failed`
ResponseID/Usage receipt. Incomplete or unknown Usage, invalid framing and
transport failures do not mint billing evidence. No Agent/Kernel, schema,
Host route, retry or legacy compatibility bridge is added.

**Case-folded Provider JSON field alias hard cut:** An exact-spelling
repeated-key check was insufficient because Go also case-folds JSON names
when matching struct fields. OpenAI `Object`/`object`, `Status`/`status` and
`Type`/`type`, or Anthropic `Role`/`role` and `Stop_Reason`/`stop_reason`,
previously allowed contradictory physical evidence to authorize local Tools.
The existing bounded Provider JSON uniqueness check now treats Unicode
simple-fold equivalent keys as ambiguous at **every object level**, including
SSE frames and encoded Tool inputs. Non-ASCII equivalents such as `ſ`/`s`
and `K`/`K` are covered. This deliberately rejects keys differing only by
case inside the same object (including otherwise case-sensitive JSON Tool
arguments); producers must choose unambiguous member names. Different
objects may reuse the same names. Rejected physical Provider framing yields
no ToolCall, ProviderReplay, forged billing receipt or SSE terminal success;
no Agent/Kernel schema, Host route, retry or compatibility bridge is added.

**Persisted ProviderReplay authority hard cut:** Previous JSON uniqueness
checks covered incoming physical OpenAI/Anthropic responses but not raw
`model.ProviderReplay.Data` restored from a durable transcript. A mutated
OpenAI replay could contain `Role=user,role=assistant`, conflicting phase or
Tool type/status, while Anthropic replay could include duplicate Tool
ID/name/type or a duplicated signed Thinking `signature`. The last-value
struct decoder and normalized Tool transcript checks could approve the
replayed content and physically resend ambiguous raw bytes to the upstream
Provider. Both replay verification entries now validate the entire bounded
raw JSON envelope using the shared strict field-uniqueness contract **before
any outbound HTTP request**. Ambiguous replay returns unsupported without
Tool execution, model request or fabricated billing; valid opaque signed/
encrypted content retains its exact original bytes. No replay-format version,
SQL schema, Host route, automatic retry or compatibility bridge is added.

This deliberately drops the former permissive acceptance of gateway
nonconformance. No API/schema/ModelInvocation field, SQL DDL, runtime status,
provider fallback, silent request rewrite or legacy bridge is introduced.
Transitory SSE deltas may already have been observed before a final
violation; only the terminal response/receipt is rejected. Any impacted
Host should configure a compatible endpoint/model instead of interpreting
unverified text as successful mandatory Tool execution. Live endpoint
compatibility still requires explicit provider/gateway verification.
See [independent regression evidence](audits/2026-11-02-provider-required-tool-response-hardcut.md).

## 2026-11-01 — Root Turn output provenance and physical-owner P1 hard cut (beta.24 candidate)

`Harness.Snapshot.Output` must represent the physical result of the
**top-level Kernel-backed Invocation**, never an arbitrary child result.
Previously, an unresolved Host Interaction could make child
`RefreshInvocation` / `ResumeInvocation` return the child's completed
Result in the parent Turn output while ordinary `Load` returned no output.
The shared assembler now ignores child snapshots and reloads the real root.

**Root physical owner authority:** A coincident Run ID is insufficient.
Any real physical root Run used by `Refresh`, `ResumeTurn`, native root
synchronization or terminal `FinalizeHostOutput` must match the frozen
Invocation's Run ID, Kind, Actor, Kernel Thread **and Goal**, even if its
`Result` is nil. Conflicts return `ErrConflict` **before** changing the
root Turn/Invocation status, writing runtime/terminal Items or resuming
Agent effects. Physical `Result` returned by read-only `Load` must pass
the same ownership proof. Pre-hard-cut roots with no verifiable frozen
Actor/Thread/Goal may be inspected read-only when no physical Result
exists; they cannot authorize status changes, output or Host ACK by
inferring identity from Session/HostThread. A truly missing Kernel Run with
documented rejected admission/no-effect still follows the original
synthetic terminal-read/Host-ACK recovery contract. Current verified
retry Attempts retain the same frozen Goal and owner but receive a new
Run ID and RequestID. For Attempt 1, the physical RequestID must reproduce
the original immutable Invocation ID via `InvocationID(TurnID, "",
CapabilityKey, physicalRequestID)`. For Attempt 2+, its physical
RequestID must equal `stableID("hretry", InvocationID, Attempt)`, as already
used by the first-party retry executor. This verifies the original request
without inventing an unpersisted ID or changing the wire schema. Root Cancel
rechecks this identity **before physical Kernel/Host Cancel**, and replayed
top-level Feature Start checks it before physical Resume. The original
Host cancellation intent and no-effect recovery sequencing remains intact.
Tests representing truly admitted roots now use canonical Invocation IDs,
frozen Inputs and original physical RequestIDs rather than arbitrary fake
identities. Missing original proof fails closed on effectful paths.

**Native child physical-owner correction:** A child Invocation's original
`Input` already freezes the root and intermediate parent Attempts. When a
Team, GroupChat, Workflow or Agent child observes a physical Kernel Run,
its Run ID, Kind, Actor, Thread, Goal and Attempt-bound RequestID must match
that frozen child/root authority before status projection, Artifact output
or native Resume. Admission and final pre-dispatch checks now validate the
real root Run rather than deriving an authoritative child Actor/Thread from
an unverified physical root. Real intermediate native parent Runs are also
checked before granting nested execution. Existing remote Handoff children
continue through their fixed ChildRunner/receipt protocol, not a generic
local Run heuristic. Only a **verified cancellation** of a never-created
child Run may project a synthetic Cancelled receipt; ordinary Refresh/Resume
cannot use it. Some earlier test fixtures with manually fabricated child
Goals, root Invocation IDs or retry RequestIDs were corrected to match
real admission, without adding a production legacy bridge or migration.

**Local RunRelation / Subtask reader hard cut:** A persisted local native
Invocation matching a Kernel Run ID is no longer sufficient physical
execution-owner proof. The existing local owner verifier now applies the
same frozen root/child ID, Kind, Actor, Thread, Goal, RequestID and Attempt
validation before native `CancelInvocation`/`CancelSubtask` callbacks,
physical approval or Run-backed Subtask projection. Unverified physical
results are not surfaced as Subtask Goal/status/Result; the existing
persisted relation/delegation facts remain readable. No alternate Handoff
route is inferred: fixed ChildRunner and independently verified raw Feature
relations keep precedence. Read-only Subtask lookup checks the frozen root,
so cancellation read-fault tests target their original **post-intent**
pre-Store boundary after that extra provenance read. The original
bounded cancellation no-effect recovery contract is unchanged; no DB
schema, public wire shape or backwards-compatibility bridge is added.

**Cross-Turn KindCapability relation owner fence:** The physical Run may
be valid for some other Invocation and still be forbidden as a Subtask of
the requesting Turn. `KindCapability` edges must now match the exact
original native child `ExecutionRefID`, frozen root `ParentRunID` and
`invocationRelationOwnerID` (including Retry Attempt), with root and child
bound to the same Turn. Misbound relations do not confer physical Subtask
Goal/status/Result read authority, even if the other tenant's Run passes
its own frozen identity check. `CancelSubtask` rejects the target against
the requested Turn **before** recording a cancellation intent or touching
the physical Canceller. It still preserves persisted relation metadata
without substituting a foreign Kernel result. Legitimate native child
relations continue working, and raw Feature/Handoff routes retain their
original separate proofs. No schema migration, new Store method, synthetic
compatibility branch or runtime authority was added.

**Application ownership:** `ExecutionApplication` has no Kernel Run. It
must not query the Kernel for a result, even when another tenant's Run
occupies its deterministic execution reference. Application outputs remain
Host-owned `Invocation.OutputRefs`, with existing Host ACK/Item semantics.
No new `Snapshot`, Output, Run, Store schema, DDL, status, compatibility
shim or automatic physical retry is introduced. The behavior is a beta
contract correction: Hosts that treated a child/foreign Result as root
output must read its original owned Item/Artifact instead. See
[round 3 audit](audits/2026-11-01-root-output-provenance-governance.md).

## 2026-11-01 — Invocation terminal projection CAS hard cut (beta.24 candidate)

**Store contract correction:** `harness.Store.UpdateInvocation` must reject
any transition from a terminal `InvocationCompleted`, `InvocationFailed` or
`InvocationCancelled` into a **different** status for the same immutable
Attempt, even when the caller supplies the current expected Revision.
`harness.ErrConflict` is the required result. The predicate belongs in the
same atomic CAS as the update, not in a pre-read. Same-status terminal
metadata repair remains supported. `Store.RetryInvocation`, with its existing
original parent/child/effect/no-effect fences and fresh Run identity, is the
only legitimate path back to `InvocationAccepted` for a retryable failure.

The Harness root projection already guarded terminal transitions. Child
`RefreshInvocation` / callback synchronization reached the shared
`syncInvocationProjection` without an equivalent guard. Memory and SQL
stores previously allowed terminal child rewrites, so both the shared
projector and the persistence boundary now fail closed. Hosts supplying
custom Harness Store implementations must adopt this stricter atomic
`UpdateInvocation` invariant before upgrading. Existing persisted terminal
records are left unchanged; audit any historical inconsistent records instead
of silently rewriting them. No Run status enum, SQL DDL, persisted schema
version, compatibility fallback or new state authority is added.

See [round 2 lifecycle audit](audits/2026-11-01-invocation-terminal-projection-governance.md).

## 2026-11-01 — Remove obsolete Direct/PrepareIntent mode terminology (beta.24 candidate)

**No Host intent router in SDK:** The currently maintained Runtime exposes
no `IntentRouter`, `PrepareIntent`, `DirectMode` or generic `Runner.Start`
API. The Host must explicitly choose one typed Feature before admission.
There is only one Agent model/Tool loop, regardless of optional Kernel
execution leasing. No new adapter, enum, field, classifier, dynamic
routing registry or compatibility entry is introduced.

**Internal naming and operator artifacts:** Internal Go helpers formerly
named `newDirectAgentInvocation`, `resumeDirectAgentStart`,
`replayDirectAgentStart` and `resumeDirectAgentContext` are renamed for the
Agent loop, with no forwarding aliases. Their names are unexported; public
`StartAgentTurn`, `SessionClient`, `PrepareRun`, `PrepareModelRequest` and
`ModelRequestPreparer` retain their signatures. New `agent.started` and
`agent.completed` events use the human-readable messages `Agent loop started`
and `Agent loop completed` rather than `Direct Agent loop ...`;
event **types**, wakeup/receipt facts and historical journal messages do
not change. The portable benchmark label is renamed to
`BenchmarkHarnessStartAgentTurnMemory` and the reviewed baseline is rekeyed
with the **same numerical reference values**, not silently rebaselined.

**Preserved execution safety boundary:** `PrepareModelRequest` projects
Context/Role/Tool schemas before the one immutable `ModelInvocation` commit.
`PrepareRun` is deferred creation of the same Agent Run, not a Host task
intent. Model/Tool durable intents, ProviderReplay, original Call ID,
cancellation grants, Kernel CAS/epoch, and physical no-effect/unknown-effect
recovery are unchanged. No SQL/schema version bump, data conversion or
compatibility bridge. See [ADR 0016](adr/0016-agent-loop-and-intent-boundary.md).

## 2026-10-31 — Indexed child parent admission and strict root/child entry (beta.24 candidate)

**PR #82 native Subworkflow child-ownership hard cut (2026-11-01):**
The built-in Workflow Subworkflow executor now persists the immutable
`KindWorkflowEffect` relation for its deterministic child before the child
can physically Start, Resume or supply a terminal receipt. The shared
`ensureEffectRelation` path uses the persisted `EffectID`, `Attempt`,
`OwnerNodeID` and explicit `EffectRequest.Mapped` (new public request field)
to retain exact fan-out ownership. A failed relation write aborts child
dispatch instead of creating an unindexed live child and allowing a later
false-positive Harness cancellation. If a relation was committed but its
acknowledgement was lost, it remains indexed while the child is not started;
subsequent cancellation without an authoritative child receipt stays
`ErrRuntimeCancellationUnverified` with a durable fence. Reconstructed
readers use the original index; unknown work must be explicitly reconciled.
Previously orphaned pre-fix children have no automatic backfill: their
physical ownership must be audited before considering cancellation complete.
Standalone Workflows without a relation registry retain their existing
unindexed mode, but Harness refuses to certify their composite cancellation.
This is an unreleased beta hard cut: no SQL DDL, persisted version bump,
legacy bridge or implicit fallback is added.

**PR #82 independent original composite route ownership correction (2026-11-01):**
For a Harness-owned Team/GroupChat/Workflow, successful local cancellation
requires a feature adapter that explicitly implements BOTH
`OwnsKernelRuntime(*kernel.Runtime) bool` and
`RecordsRelationsTo(runrelation.Recorder) bool`. Absent methods are **not**
implicit permission. The built-in native runners expose both attestations;
`NewRunner` rejects a concrete native Feature bound to a different Kernel
before admitting any Turn. A Host wrapper forwarding only Start/Resume (or a
Workflow's ResolveWait) can still be assembled, but its local cancellation
fails closed with `ErrRuntimeCancellationUnverified` unless it also provides
truthful original route/recorder proof. Merely sharing a recorder while
executing in another Kernel is not sufficient. Existing unprovable in-flight
runs require actual execution-owner reconciliation or quarantine, never a
fabricated local terminal receipt. A definitively rejected pre-effect Start
and an undispatched Accepted child retain the existing no-effect path.
A cancellation fence may now remain open while the parent Kernel is still
Running; a repeated Cancel may report `ErrConflict` until ownership is
reconciled. No new persisted schema, SQL DDL, router, recovery bridge or
automatic compatibility fallback is introduced.

**PR #82 composite cancellation index-ownership correction (2026-11-01):**
A root or nested Team/GroupChat/Workflow with an existing physical Kernel Run
can no longer report successful cancellation from an empty or absent
`RunRelationSource`. The original Harness Invocation execution class—not an
unrelated same-ID local Kernel Run—selects the composite ownership boundary.
The native composite Feature must have the *exact* original recorder instance
that Harness reads. Missing/mismatched native recorder identity returns
`ErrRuntimeCancellationUnverified` and does not close an already committed
cancellation intent after the parent physical Cancel. Host-defined Feature
adapters retain responsibility for accurately recording all physical children
in their supplied index. Hosts must wire one shared, durable relation source
before relying on composite cancellation; for existing unindexed work,
reconcile the actual ChildRunner first instead of manufacturing empty child
proof or marking the Turn cancelled. A never-created physical composite Run
retains its separate definitive no-effect recovery. This narrows the successful
cancellation contract but introduces no SQL DDL, persisted version, new Host
router, implicit fallback or compatibility bridge. See the [post-CI audit](audits/2026-11-01-pr82-feature-route-proof.md).

**PR #82 mixed ownership and child Interaction correction:**
Native child cancellation closes over both RunRelation and frozen/Item
ancestry, including native grandchildren behind completed Application
intermediaries. Unrelated siblings are not selected for physical cleanup.
Child Interaction response callbacks require their frozen parent Attempts
to remain live before and after the dispatch claim. A final pre-callback
rejection returns the existing no-effect error and resets only that new,
undispatched claim. Already-Running unknown callbacks remain unchanged.
No new Store API, persisted receipt, schema or state enum. See [second audit](audits/2026-10-31-pr82-mixed-scope-and-interaction-parent-fence.md).

**PR #82 direct-target and Application subtree cancellation correction:**
Direct `CancelSubtask` of an external RunRelation member now fails closed
with `ErrRuntimeCancellationUnverified`, matching traversal-based cleanup.
Revoking a budget or observing a terminal parent does not confirm subtree
cancellation; clients must preserve the explicit `CancelStatus`/`CancelError`
receipt. Root and intermediate Application cancellation now fence nested
claims and reject unresolved effects with `ErrApplicationOutcomeUnknown`.
Exact terminal Application Invocations can resume their own pending intent
without a Kernel Run. No new Store API, SQL DDL, cancellation protocol or
state enum is introduced. Handoff ID/Goal/RequestID checks use Kernel's
canonical request values; Actor/Thread remain exact. See [independent audit](audits/2026-10-31-pr82-subtree-cancellation-and-canonical-identity.md).

**PR #82 terminal-parent / descendant cancellation completion hard cut:**
A `Failed`, `Completed` or `Cancelled` parent Run/Invocation/Turn is **not**
evidence that its Team/Workflow/GroupChat/remote ChildRunner descendants are
terminal. `Runner.Cancel`, `CancelInvocation` and `CancelSubtask` no longer
silently return a successful no-op or skip RunRelation traversal solely
because the parent is terminal. They use the existing cancellation intent
and physical descendant checks. Locally verifiable children are cancelled;
related physical child IDs absent from the local Kernel return
`ErrRuntimeCancellationUnverified` and retain the original intent for the
execution owner to reconcile. Verified never-dispatched Handoff children
remain no-effect; true pre-Create failed Agent admissions without child
Invocations, Delegations, RunRelations or pending grants preserve their
previous safe terminal replay. Kernel's original Failed/Completed outcome is
not rewritten to `Cancelled`. This deliberately narrows the success contract
without adding a remote Cancel RPC, new Store API, SQL DDL, schema version,
state machine or compatibility fallback. See [terminal descendant cancellation
remediation](audits/2026-10-31-pr82-terminal-descendant-cancellation-hardcut.md).

**PR #82 subsequent independent P1 remediation (Subtask / custom Cancel / terminal recovery):**
A Delegation Subtask no longer reads a coincidentally named local Kernel Run
unless a fixed original Handoff ChildRunner explicitly certifies observation
of the exact Harness Kernel and the frozen child/parent/Delegation identity
matches. Remote/dynamic/unproven routes retain the last durable Handoff Item
status; it can remain `queued` during unknown external work, but no foreign
local status, Goal, approval or result may enter the product projection or
short-circuit `CancelSubtask`. Middleware-bearing native Agents may attest
only to read-only same-Kernel identity, not Kernel-fenced physical Cancel.

Successful custom `RuntimeCanceller.Cancel` replies must have exact original
Run identity, **terminal status**, and a fresh matching terminal observation
in the Harness-owned Kernel. A nonterminal, foreign or unknown reply returns
`ErrRuntimeCancellationUnverified` (Handoff retains
`ErrHandoffCancellationUnverified`) and keeps the original cancel intent
open. Hosts performing external cleanup must reconcile the corresponding
local Kernel terminal state before claiming a successful Harness Cancel.
A root Run already Failed/Completed can now finish full descendant cleanup
and project its **actual** terminal result under its own cancellation intent;
if remote cleanup remains unknown, a subsequent Cancel may resume the same
intent under that exact terminal root. `Refresh` still cannot close it.
This is a pre-stable behavior hard cut; no compatibility fallback, new
schema/version, SQL DDL, or invented external cancellation receipt. See
[final merge re-audit remediation](audits/2026-10-31-pr82-subtask-custom-cancel-and-terminal-root-hardcut.md).

**PR #82 final independent merge-audit P1 corrections (native Cancel, Refresh):**
The exact native `*kernel.Runtime` used for `harness.Dependencies.Cancellation`
MUST be the same instance as `Dependencies.Runtime`, not a second Kernel
containing identically named Runs. `NewRunner` rejects wrong native composition
with `ErrInvalidRequest`, and an operation-level guard refuses a foreign native
Cancel with a no-effect `ErrConflict`. Handoff keeps its stronger route-owned
`ErrHandoffCancellationUnverified` behavior. A root `Refresh` may now return
`ErrConflict` when its Kernel Run is terminal but an unclosed cancellation
intent still holds unknown remote child cleanup: only a completed owner
`Cancel` may project the terminal Turn. Previously a Refresh could claim
`TurnCancelled` while the remote Handoff remained running.

`RefreshInvocation` of a Handoff child may no longer read arbitrary Harness-
local Runs with the same ID. Only a fixed local `handoff.New` Coordinator with
an explicitly same-Kernel `LocalKernelChildRunner`, plus exact frozen parent
and delegated child identity, may project a local child snapshot. Remote,
dynamic and custom Handoff routes fail closed with
`ErrHandoffCancellationUnverified`; use the original ChildRunner-owned
read-only reconciliation (with parent authority), not a local RunID lookup.
This is a deliberate pre-stable behavior hard cut without fallback, DDL,
schema version changes or reminted external outcomes. See
[three P1 final-Head remediation](audits/2026-10-31-pr82-independent-final-merge-three-p1-remediation.md).

**PR #82 further P1 Handoff cancellation hard cut — local execution owner:**
Even an exact match on ChildRunID, Run kind, Tenant/Actor/Thread, Goal and
RequestID does **not** prove the actual ChildRunner's Kernel: independent
Kernel Stores can contain identical Agent Runs. Handoff physical-effect
cancellation now requires both the original immutable parent/child/grant
proof **and** explicit local composition identity: a fixed
`handoff.New(child)` Coordinator whose `handoff.LocalKernelChildRunner`
attests to the exact Harness `*kernel.Runtime`, paired with either the
same native `*kernel.Runtime` Canceller or a trusted
`harness.LocalKernelCanceller` attesting to that Runtime. A dynamically
resolved `handoff.NewRouted` route, custom HandoffStarter, unproven
ChildRunner/Canceller or foreign Kernel pointer can no longer cancel a
Handoff merely because the Run fields match. Native `agent.Runner` only
attests for a middleware/preparer-free Kernel-fenced composition. A custom
Cancel returning a matching but nonterminal Run is not a cancellation receipt.
Never-dispatched Handoffs may use existing synthetic no-effect cancellation,
but it must not issue a physical Cancel against a coincidentally present Run.

Hosts MUST preserve the fixed ChildRunner/Kernel binding for admitted work
across restarts; for dynamically routed or remote work without proof, retain
`ErrHandoffCancellationUnverified` and reconcile/quarantine explicitly.
These changes narrow pre-stable cancellation behavior. New named proof
interfaces replace heuristic inference; no Store API, persistence format,
SQL DDL, schema version, duplicate cancellation protocol or compatibility
bridge. See [final route ownership remediation](audits/2026-10-31-pr82-handoff-route-owned-cancellation-hardcut.md).

**PR #82 final independent cancellation hard cut (two P1s):** A concrete
native `*agent.Runner` is no longer sufficient proof that a running Start may
hand cancellation to Kernel CAS. The exact Agent must use the same Kernel
Runtime as Harness/Canceller **without Host Run/Model/Tool middleware or Model
request preparer**. These extensions may execute physical callbacks after
Kernel cancellation; their unsettled Start Grants now reject concurrent
`Cancel` with `ErrConflict` until durable settlement. This is a deliberate
pre-stable behavioral restriction; no implicit cancellation of Host-owned
effects. For routed Handoff children, a locally present Run with the requested
ID is not cancellation authority. The frozen Delegation/parent Run provenance
and complete Handoff child identity (kind, Tenant/Actor/Thread, Goal and
RequestID) must match before local Cancel or terminal projection; foreign
collisions return `ErrHandoffCancellationUnverified`, leaving the original
intent and external task untouched. A custom Canceller's returned snapshot
must pass the same identity check. No new DDL, version, Store API, migration
or compatibility bridge. See [independent P1 remediation](audits/2026-10-31-pr82-native-middleware-and-local-handoff-cancellation-remediation.md).

**Go API behavior hard cut:** `Runner.RefreshInvocation` and
`Runner.ResumeInvocation` are child-only APIs; passing a top-level
Invocation ID (empty `ParentItemID`) now returns `ErrInvalidRequest`
before any projection or physical dispatch. Root callers must use
`Runner.Refresh(turnID)` (all root Features), `Runner.ResumeTurn(turnID)`
(for the native Agent), or their explicitly selected root Feature's
start/replay/Continuation path. The old root Application convenience read
through child entrypoints is deleted rather than bridged. This does not
change legitimate `RetryInvocation` handling for frozen root attempts.

**Child admission and indexed lookup:** A child `Start*Invocation` now
requires a nonempty `ParentItemID`, explicitly rejecting missing parent
identity before creating child state. The shared optional Interaction
parent remains optional. Existing parent ID validation uses one
`Store.GetItem` call, verifying the global ID, exact owning Turn and
positive persisted Seq; missing/foreign IDs are invalid, corrupt Items
or Store errors fail closed. The independent final pre-dispatch ancestor
liveness fence remains authoritative: admission lookup is not permission
to execute after a parent terminates. The PR #82 independent P1 review
also closed an ownerless-parent gap: after a durable child dispatch grant
(or Application effect claim), the last pre-effect check always validates
the root Invocation and, for Runtime roots, its exact Kernel Run status.
A terminal/missing root rejects child effects even when the parent Item
has no Invocation owner. A second PR #82 audit proved a cross-Attempt gap:
an old Accepted child could otherwise replay under a new live root after
`RetryInvocation` rotated the root `ExecutionRefID`. Every new typed Child
or delegated Agent (RoleID or MemberID) now seals a `harnessRoot` binding (root Invocation
ID, exact execution Ref ID and Attempt) inside the existing hashed
`Invocation.Input`. A replay or final physical dispatch must match the
original root Attempt; no automatic rebinding is permitted. The third
independent PR #82 audit additionally froze every *intermediate* parent
Invocation's ID, ExecutionRefID and Attempt in `harnessRoot.parents`,
including inherited delegation owners. Final pre-effect validation
rejects stale or unsealed ancestor Attempts and uses direct indexed
`GetInvocation` rather than materializing the whole Turn's Invocation list. Host Application roots use their durable root
Invocation, without a synthetic Kernel Run; a claimed Application root can
admit an Application child, never a native child lacking a Kernel parent.
This is a fail-closed correction, not permission to retry ambiguous effects.
Every delegated Handoff (both RoleID and MemberID-only) now requires
a standard, child-owned physical execution grant and post-grant frozen
ancestor check before starting a remote ChildRunner. An active cancellation intent prevents that grant; a
missing/uncertain child outcome keeps it unresolved and blocks a duplicate
Handoff start. The existing append-only grant uses phase `handoff-start`,
not a synthetic Kernel Run or alternate Store protocol. Handoff's direct
`ChildRunner` observation now requires the returned Snapshot.Run.ID to
match the requested ChildRunID, with a recognized Kernel status **and an
authorized child Run kind**, on Load, Start and Refresh. Only a native
Agent Run or an explicit `a2a.remote` shadow-Agent Run is eligible; an
unrelated Workflow/Team/GroupChat/custom kind, even with the correct ID
and a terminal status, cannot complete a Handoff grant. Empty,
mismatched, untyped or invalid snapshots cannot be projected as a
valid Delegation or complete the grant. Invalid observed
snapshots return `ErrChildRunUnverified`; a StartRun failure without any
snapshot preserves its original error and remains outcome-unknown.
The sixth independent PR #82 audit additionally rejects a nested child
whose non-root Application parent is still `InvocationAccepted`: its
Host-effect claim has not committed, and a frozen Attempt alone is not
execution authority. The same existing ancestor guard applies at child
admission and after the child's own effect-claim CAS, before any Host
callback. A claimed live Application parent remains eligible. No new
persistence format, status or compatibility bridge is introduced.

**Persisted JSON hard cut (no SQL migration):** The existing indexed
`Store.GetItem` contract (PR #79), Kernel Run, statuses, IDs, receipts,
CAS, SQL tables and schema versions remain unchanged. **Child
`Invocation.Input` changes**: new child and *all* delegated Agent
records, including MemberID-only, include the immutable hashed
`harnessRoot` field. Incomplete
children created before this candidate must be drained or explicitly
isolated before rollout. Missing proof fails closed, including during
retry/resume; children missing the full new parent chain also fail closed.
Memory and PostgreSQL Retry now block on any unresolved Running child
Application effect or unfinished Turn physical dispatch grant, even for an
intermediate or unrelated sibling Attempt. This may conservatively delay
retry until the previous effects have authoritative receipts; do not
backfill, rehash, infer ancestor authority from current state or replay
unknown effects. There is no compatibility bridge, dual root path,
implicit Intent Router or version bump. Hosts with root-ID
`RefreshInvocation`/`ResumeInvocation` callers must update their source.
An unknown Handoff outcome retains its original child Attempt and pending
physical grant until explicit **read-only** verification or quarantine.
Neither a missing remote Run nor a transport error proves no effect;
do not manually close the grant, rotate its ID, or repeat StartOrLoad.
Hosts operating remote ChildRunners must return an authorized Agent or
A2A shadow Run kind, not an arbitrary custom Kernel kind. There is no
fallback to the prior unfenced MemberID path.

**Handoff retry/resume and context hard cut (eighth PR #82 audit):**
A Role-selected *or* MemberID-only delegated child is an externally routed
Handoff Invocation, **not** a native Agent simply because its execution class
is `agent`. The frozen, hashed Delegation Input and deterministic Invocation
identity now distinguish both forms without consulting optional `RoleID`.
`RetryInvocation` rejects Handoff children with `ErrConflict` **before**
rotating their Attempt/ExecutionRefID; `ResumeInvocation` and the shared
Interaction Agent continuation reject them with `ErrInvalidRequest`
**before** recording any physical dispatch grant.
The old `startRetriedRole` adapter (which used `runner.agent.StartRun` instead
of the original Handoff route) is deleted. Neither method silently switches
the remote Member, Role policy, context, model or tool authorization to a
local Agent. Both delegated forms also exclude supervisor Context Window
rehydration on direct child Run Resume. Operators must observe/reconcile the
original ChildRunner execution, not infer permission to start a new Run.
Finally, a returned Handoff receipt must preserve the complete execution
policy sealed in the child Invocation's hashed Input: Member/Role destination,
Goal, Instructions, Model and ModelOptions, ordered ToolKeys and InitialToolKeys,
HostedToolGrants/versions, and Limits. Only Status, Result and ErrorCode/Error
may change; nil and allocated-empty slices remain equivalent. The received
reply is checked against an independently decoded persisted source, not the
caller-owned slice backing arrays that a custom ChildRunner could mutate.
A mismatched reply remains outcome-unknown with the original grant unresolved
and replay blocked. A mismatched request is rejected before remote execution.
ModelOptions compare after the same `encoding/json` wire canonicalization used
to seal the Input, so harmless original whitespace/escaping is not mistaken
for a changed policy; malformed or semantically altered options still fail.

**Remote Handoff cancellation proof (tenth PR #82 audit):** Both root Turn
cancellation and direct `CancelInvocation` must distinguish an external
ChildRunner Run from a local Kernel Run. `kernel.ErrNotFound` in the Harness
Kernel is not a remote cancellation receipt. If a frozen Role or Member-only
Handoff child has any potentially effectful physical dispatch grant, the
previous synthetic missing-Run `Cancelled` projection is forbidden.
`ErrHandoffCancellationUnverified` preserves the original child Invocation
and unresolved cancellation intent; a root may already be cancelled locally
while its remote child remains unverified. Only an unissued grant or the
existing definitive, matching-owner `physical_dispatch_rejected` receipt
permits the no-Run/no-effect cancellation path. Old unsealed Handoff children
lack trustworthy no-effect provenance and fail closed. A live `a2a.remote`
shadow Run must not be cancelled through the default native Kernel Canceller:
this would stop the local shadow without cancelling its remote A2A Task.
A separately composed Host `RuntimeCanceller` owns the remote cleanup
contract; ordinary local Agent Runs remain cancellable as before. Host operators
must provide a separately proven remote cleanup/reconciliation route, or
explicitly quarantine unresolved child effects. Do not mark the child
cancelled, close its intent, retry its Attempt, or redispatch its Handoff
based on local absence alone.

**Historical parent Item and Handoff Actor hard cut (subsequent P1 review):**
An existing Item's immutable `RunID` is execution-attempt provenance,
not permission to attach a new child to its stable Invocation owner after
Retry. Admission and the final dispatch fence now reject Tool/Message/
Artifact/Approval/Context/Diagnostic Items from previous physical Runs.
A valid nested RunID can still be authorized by the existing indexed
RunRelation `GetByChild` chain, but a missing relation fails closed.
Delegation Items use their persisted `ParentRunID` and `ChildRunID`:
`Item.RunID` points to the delegated child, not its owner. Missing or
mismatched persisted Delegation provenance can no longer grant child
admission. Host-owned no-Run Items remain unmodified.

**Go API hard cut:** `handoff.Coordinator.Refresh` now requires
`Refresh(ctx, parent kernel.Snapshot, delegation)`; callers must load
and provide the authoritative parent Run, including nonempty TenantID,
ActorID, Thread Kind and Thread ID. The same exact Actor/Thread comparison
is mandatory for `StartOrLoad` (both Load and Start branches). A ChildRunner
with the right ID, kind and status but different ownership is unverified;
it cannot project a foreign result into a Delegation or settle the dispatch
grant. A2A shadow Runs retain the owning local parent's identity. No
legacy two-argument Refresh overload, inferred Actor mapping or fallback
is maintained.

**PR #82 follow-up hard cut — task identity and retry liveness:**
Handoff's accepted child Run must also have the exact
`Run.Goal == Delegation.Goal` and
`Run.RequestID == parent.Run.ID + ":" + Delegation.ID`. Matching Run ID,
Actor/Thread, kind and terminal status alone cannot prove task identity.
Load/Start/Refresh reject absent or altered values with
`ErrChildRunUnverified`; Harness retains the Handoff grant and never
projects a foreign Result. Hosts providing custom ChildRunners must
persist and return the original StartRequest Goal and RequestID.

A settled physical Start grant proves only that dispatch returned. It is
not a terminal outcome. Store `RetryInvocation` now blocks Root and
intermediate retries while any other child Invocation in the Turn is
Running, WaitingInput or PausedBudget, or while an Accepted child has a
possibly executed physical grant (including a settled remote Handoff Start).
An Accepted child that never acquired a grant, or received only matching,
first-party `physical_dispatch_rejected` receipts, remains eligible for
the original crash-recovery semantics. This barrier is deliberately
Turn-wide and executed under the same Memory mutex / SQL Turn row lock as
grant and Host-effect admission; no inference from terminal parent status
or from grant settlement can bypass it. Operators must reconcile or
quarantine unresolved children before a new parent Attempt.

**Go source hard cut — RunRelation composition:** The
`harness.Dependencies.Relations` field requires
`harness.RunRelationSource` (the existing `Ensure`, `ListChildren`
and indexed `GetByChild` methods). A recorder-only or ListChildren-only
adapter no longer compiles as an optional half-implemented dependency.
There is no runtime type-assertion fallback. Hosts not composing a
relation-dependent capability may still omit Relations, but then cannot
authorize nested physical Run descent.

**Further PR #82 P1 hard cut — non-Invocation RunRelation descendants:**
A Failed/Cancelled Team, Workflow or GroupChat can still own a running
TeamMember/WorkflowEffect/GroupChatSpeaker Run even when **no Harness child
Invocation exists**. A FailFast Parallel Team with one failed and one
Running Member reproduced this after the parent's physical Start grant
had already settled. Root Retry rotated its Attempt and abandoned the
remaining physical member. The prior Invocation-only retry fence was
insufficient; querying a separately persisted RunRelation/Kernel before
the retry CAS would not close the cross-store admission race.

Memory and PostgreSQL/SQLite `Store.RetryInvocation` now fail closed on
any terminal, previously effectful Team/Workflow/GroupChat, whether it
is the rotating Invocation or another terminal child in the same Turn.
A **missing physical grant** on a terminal composite is not proof that
no Member/Effect/Speaker was created. To allow an explicit retry,
**every** original composite physical dispatch grant must be paired with
an exact same-owner, same-Run no-effect receipt
(`physical_dispatch_rejected` or `feature_start_no_effect`). A
`physical_dispatch_returned` receipt proves that the Feature ran, **not**
that all of its independently routed descendants terminated. Such
effectful automatic composite retries are deliberately unsupported
until an atomic transitive cleanup/terminal proof contract exists;
do not use a non-transactional relation scan as a compatibility bypass.
Safe first-party pre-dispatch rejection retries continue to work.
Previously supported optimistic retries of failed/cancelled composite
features after actual physical execution will now return `ErrConflict`.
This is a pre-stable Go behavioral hard cut, with no schema or wire
migration and no compatibility adapter.

**Additional PR #82 P1 hard cut — authoritative Grant settlement and Item origin:**
A physical Dispatch Grant now has exactly one verifiable completion fact.
A Diagnostic Completion must reference the original Grant, have a later
sequence, the exact same Turn/Invocation/Run, and one recognized physical
boundary. Memory and PostgreSQL Store append reject foreign, duplicate and
contradictory completion claims under the existing Turn lock. All
`PendingExecutionDispatch`, Retry, native recovery and Handoff cancellation
checks use this same closed-set verifier. Missing, conflicting, unknown or
mismatched historical receipts retain the unsettled physical fence; neither
an unrelated Completion nor a later `physical_dispatch_rejected` can cancel
an earlier `physical_dispatch_returned` and grant an unsafe Retry.

An Item with a nonempty `InvocationID` but no physical `RunID` cannot serve
as child-execution parent authority. Prior to this hard cut, an old runless
Tool Item still attached to a stable Root Invocation could create a new Team
after Root Retry. Truly Host-owned Items with neither InvocationID nor RunID
retain their no-Run semantics; owned Items must preserve their original Run
provenance. Existing incorrectly stamped Items must be drained/quarantined
rather than rebound to a new Attempt. This changes pre-stable behavior and
test fixtures without adding Item columns, Store APIs, schema migrations or
compatibility adapters. See [ADR 0015](adr/0015-indexed-child-ownership-and-root-entry-boundary.md)
and [dispatch receipt and Item-origin remediation](audits/2026-10-31-pr82-dispatch-settlement-and-runless-origin-remediation.md).

**Further PR #82 P1 cancellation hard cut — composite Start in flight:**
A Team/Workflow/GroupChat physical Start can create its parent Kernel Run
before dispatching any Member/Effect/Speaker; its unsettled Harness
Dispatch Grant is still in flight. Previously, Cancel saw the parent
Kernel Run and allowed cancellation to finish, while the original
Feature callback subsequently started a new external child. Root and
subtree Cancel now reject that unfinished composite Start (`ErrConflict`)
even if its Kernel Run already exists. The only Start-grant bypass is for
a verified **concrete native Agent** with matching Invocation, physical
Run and Agent kind, whose RuntimeCanceller is the exact same Kernel
Runtime; Kernel CAS or a bound Epoch owns subsequent Agent dispatch. Custom Agents and other Runtime Features never acquire
this privilege from Run existence alone. Callers must retry Cancel after
the physical Start settles; no synthetic cancellation, implicit remote
cleanup, legacy workaround, Store API or schema migration is added.
See [ADR 0015](adr/0015-indexed-child-ownership-and-root-entry-boundary.md)
and [independent composite-start cancellation remediation](audits/2026-10-31-pr82-composite-start-cancellation-fence-remediation.md).

No new persistence table, schema version, alternate router, or compatibility
bridge is introduced. Reconcile or quarantine incomplete historical
Handoff Invocations rather than guessing their execution provenance.
See [ADR 0015](adr/0015-indexed-child-ownership-and-root-entry-boundary.md),
[PR #82 seventh remediation](audits/2026-10-31-pr82-member-handoff-run-kind-remediation.md),
[eighth provenance/receipt correction](audits/2026-10-31-pr82-handoff-provenance-and-receipt-hardcut.md),
[ninth frozen-execution receipt correction](audits/2026-10-31-pr82-handoff-frozen-execution-receipt-remediation.md),
and [tenth remote Handoff cancellation correction](audits/2026-10-31-pr82-remote-handoff-cancellation-remediation.md).

## 2026-10-30 — Host command presentation removed from Harness (beta.24 candidate)

**Go public API hard cut:** `harness.CommandDescriptor` no longer carries
`Trigger`, `Title`, or `Description`. `FirstPartyCommandDescriptors()` and
`(*CommandCatalog).Resolve()` are deleted; no implicit `/team` or `/workflow`
commands or Host-specific workflow-definition grammar ship with the SDK.
Hosts must compose explicit capability descriptors, own command menus and
slash triggers, and call the existing typed `StartAgentTurn`/
`StartTeamTurn`/`StartGroupChatTurn`/`StartWorkflowTurn`/
`StartApplicationTurn` entry points. The `CommandCatalog` remains only a
frozen execution-authority set for `harness.invoke_capability`, not an
intent classifier or dynamic plugin registry. Its first-party executable
child contracts are closed to matched Team/Workflow class and key; custom
Application commands require an explicit Application class and kind.

**HTTP/TypeScript contract hard cut:** `GET /harness/commands`, its
`listHarnessCommands` OpenAPI operation, `harnesshttp.Dependencies.Commands`,
`harnesshttp.Handler.ListCommands`, the HTTP `CommandResponse`, the client
`harness.commands.list()` and `HarnessCommandDTO` are **removed outright**.
Hosts own discovery and presentation, including authorization-aware command
menus, and call typed Runtime capability entries directly. The Runtime
HTTP service does not expose a substitute command registry, compatibility
route, renamed JSON payload or shim.

**Frozen config/persistence impact:** Command descriptors are part of the
hashed `ConfigSnapshot`. JSON decoding now rejects unexpected descriptor
fields, including old Host presentation metadata, rather than accepting
and silently losing them with the legacy ContentHash. This is a pre-stable
breaking change to persisted Harness Turn configurations, even with no SQL
DDL changes. Before upgrading, stop old workers, inventory Runs/Turns using
old command descriptors, drain/reconcile/quarantine nonterminal work and
restart only with compatible new Host descriptors. Never mutate immutable
config hashes or replay an unknown physical Model/Tool effect. Existing
`ExecutionClass`, Invocation/Run identity, Kernel six statuses, Tool
receipts and `SessionClient.Prompt` are preserved. No bridge, schema bump
or old-symbol forwarding aliases. See [ADR 0014](adr/0014-host-command-presentation-boundary.md).

## 2026-10-30 — P3 canonical multimodal Model Message (beta.24 candidate)

**Breaking normalized Go/persistence contract:** `model.Message.Content`
is now exactly one **ordered `[]model.ContentPart`** rather than a
`string`. The old JSON `"content":"text"` representation is **rejected**
when unmarshalling `model.Message`; the new wire/storage representation
is `"content":[{"kind":"text","text":"text"}]`. Host Model adapters, custom
Model Clients, Context providers, persisted transcripts, fixture data and
external Go consumers **must** update together. Use `model.TextParts(text)`
to construct text-only messages, and `model.PlainText(parts)` only when
the caller explicitly requires all-text evidence. There is no parallel
`Images`/`Attachments` field, typed/string dual read, JSON converter,
Schema version bump or compatibility bridge.

**Closed media blocks:** The only valid `ContentPart.Kind` values are
`text`, `image`, `file` (PDF) and `audio`. A media block has a single
`MediaSource{Kind:"url"|"file_id"}` and a required allowlisted MIME:
PNG/JPEG/WebP/GIF for images, PDF for documents, MPEG/WAV for audio.
URL sources require exact HTTPS syntax, no embedded authentication,
fragments, data URI or raw/base64 bytes. File IDs are **Provider-scoped
Host-owned references**, not cross-provider execution grants. Only
`RoleUser` can carry non-text media; System/Assistant/Tool content stays
text-only, with Tool calls, ToolCallID and signed ProviderReplay retaining
their independent authority. Unsupported or malformed media fails closed
rather than being stringified or silently skipped.

**Provider support is narrower than the Core shape:** OpenAI Responses
maps ordered user blocks to `input_text`, `input_image` (`image_url`
or `file_id`), and `input_file` (`file_url` or `file_id`). Anthropic
Messages maps them to `text`, `image` or `document` with exact `url`
or `file` sources. Both shipped adapters **reject referenced audio
before HTTP dispatch**: no implicit network fetch, base64 conversion
or transcription. Existing streaming output, Tool IDs and signed/
encrypted ProviderReplay remain unchanged, and replayed assistant
text is validated against the normalized ordered text blocks.
Video, embedded binary media and multimodal Tool/Assistant output
are outside this P3 contract. The high-level Harness/Agent Start
Goal and public HTTP/TypeScript Start DTO remain text-only: this
change does **not** claim media upload or a Host attachment API.

**Frozen effects and token safety:** `CloneMessages`/`CloneRequest`
deep-copy `MediaSource` pointers. The frozen `ModelInvocation` hash
covers media Part kind, order, MIME and exact URL/FileID; post-intent
changes fail before physical Provider dispatch. Context persisted
checkpoints/portable artifacts retain ordered media and hash lineage.
Archive system guidance never promotes historical raw URL/FileID
values into synthetic system instructions. A remote media reference's
JSON byte length is **not** a bound on decoded image/PDF/audio tokens:
managed Context `AssessModelRequest` now requires a successful
trusted, model/provider-aware exact `TokenCounter` for media.
Unknown/failed counter gives `ErrModelWindowUnknown` rather than
speculatively admitting the request. Text-only byte-based fallback
remains unchanged **only for the canonical typed request**.

**P1 token admission API hard cut (PR #80 follow-up):**
`context.Manager.AssessRequest(ctx, any, ...)` is removed. It
accepted arbitrary JSON-serializable maps/structs but only detected
media on `model.Request`, permitting a disguised image/PDF to reach
the text-only byte fallback without a `TokenCounter`. The **only**
admission API is now `AssessModelRequest(ctx, model.Request, ...)`.
Host data arriving as JSON/maps must be decoded and validated as a
canonical `model.Request` before assessment, not passed directly to a
generic estimator. Existing consumers of `AssessRequest` must change
their source to the typed entrypoint; there is no converter, `any`
overload, legacy shim or exception for custom serialized requests.

**Cutover:** Pause old workers and admissions, inventory **all**
nonterminal Agent Runs / ModelInvocations and Context checkpoints
containing legacy string Content, then drain, reconcile or
quarantine the old durable work before activating the next
unreleased beta.24 cohort. Never manufacture new Model request
hashes, transcode opaque ProviderReplay, or reissue an uncertain
physical Model/Tool effect. Completed historical records can be
retained for separate archival reads but old normalized transcript
data is not automatically reinterpreted. Existing beta.23 tags
are immutable. No Kernel status, SQL DDL, media byte ledger, new
execution permit or backward compatibility adapter is added.
See the [P3 independent audit](audits/2026-10-30-model-message-multimodal-hardcut.md).

## 2026-10-30 — Harness parent Item indexed Store reads (beta.24 candidate)

**Breaking Host persistence contract:** `harness.Store` now requires
`GetItem(context.Context, string) (harness.Item, error)`. A Store
implementation previously supplying only `AppendItem` and `ListItems`
no longer compiles; update the concrete adapter and the explicit
consumer interface. `GetItem` resolves one globally unique immutable
Item ID, returning `ErrNotFound` when absent, `ErrInvalidRequest` for
an empty ID, and a defensive copy of mutable JSON payloads. It must
not invent an Item, return another Turn's Item, or scan a full Turn
to satisfy a single lookup. Memory uses its existing `itemIDs` index;
PostgreSQL uses the existing `agent_harness_items.id` primary key.
No optional-interface detection, ListItems fallback, SQL DDL, schema
version bump or alternate cache is introduced.

**Effect safety preserved:** `requireLiveInvocationParents` no longer
materializes all Turn Items just to validate one child. It follows
the exact `ParentItemID` chain by indexed `GetItem` while retaining
cycle detection, exact Turn ownership, positive persisted Seq, live
parent Invocation checks and the original Kernel parent Run liveness
checks. A missing/foreign/corrupt parent still fails closed before
physical dispatch. Existing pre/post-claim and cancellation fences
remain in place, with no new execution status or permission grant.

**Paged Memory reads:** `MemoryStore.ListItems` still returns at most
500 cloned Items with an exclusive `afterSeq` cursor, but now uses
binary search on the immutable append-ordered per-Turn Seq instead
of scanning every earlier page. The existing bounded PostgreSQL
`ListItems` SQL query is unchanged. APIs that explicitly request
full Turn/Timeline histories still materialize that history; this
change does not claim all large-history reads are constant-time.

**Measured admission:** An Apple M4 benchmark with a single
live Host Application parent at 500/2,000/10,000 Turn Items showed
the old parent fence at about 90 μs / 0.58 MB, 0.47 ms / 2.70 MB,
and 2.50 ms / 15.29 MB per call, respectively. Indexed parent
checks now take approximately 0.12 μs / 8 B for all three sizes.
Real PostgreSQL two-connection tests confirm one primary-key SQL
SELECT per Item lookup; 500-boundary cursor and nested/terminal
parent guard regressions pass. These microbenchmarks are not
end-to-end Host request latency guarantees. See the
[parent Item lookup audit](audits/2026-10-30-harness-parent-item-indexed-reads.md).

## 2026-10-30 — Hosted Tool anonymous terminal accounting hard cut (beta.24 candidate)

**Removed:** A Provider Hosted Tool `completed`/`failed`/`error`/`cancelled`
terminal status **without a stable Provider-owned Call ID** no longer
certifies a separately chargeable execution. Previously two identical
anonymous terminals each increased `HostedToolCalls` and `ToolCalls`
despite having no cross-response deduplication identity. Both terminal
and unfinished anonymous facts now return `budget.ErrInvalidUsage`
when Harness shared-budget accounting is enabled; whitespace-only
IDs are also anonymous. The original Model reservation and its native
allowance stay **Dispatched + Held**, instead of settling guessed
charges or silently refunding them. A response containing both named
and anonymous Hosted Tool facts fails the entire atomic transfer:
no partial related receipts or Model settlement are committed.

**Valid continuation:** With a genuine stable Call ID, existing
pending-to-terminal receipt promotion, replay deduplication and
exact once-per-Call accounting stay unchanged. After an anonymous
unknown result, the identical frozen Model Invocation cannot
automatically reissue its physical request. Another independently
authorized Model Invocation may provide a final **text-only** answer
with zero NEW native Tool allowance while the old claim remains
Held; it does not reconcile or refund the unidentified effect.

**Historical reads:** Settled Model reservations written before this
hard cut might contain anonymous terminal facts already charged as
numeric usage. The read-only `ToolUsage.HostedCalls` retains those
durable historical ledger totals rather than silently rewriting
them, but `HostedCallsByKey` no longer attributes anonymous records
using synthesized Model-response position IDs. `Incomplete` is true
until the historical discrepancy is explicitly reconciled by the
Host. This is a projection correction, not a Store mutation,
automatic migration or new Provider identity.

**Host adoption:** Provider adapters that want Hosted Tool budget
settlement must expose the *actual* Call ID for every native effect
they report, including failed/cancelled terminals. Never hash
provider output, ToolKey, array index or response ID to stand in for
the missing physical Call ID. Inspect, drain or explicitly quarantine
old pending anonymous Model reservations before beta.24 activation;
external billing invoices and Host-owned reconciliations remain
separate from a guessed SDK count. There is **no** SQL migration,
Kernel schema/status/version change, compatibility bridge or new
Hosted receipt ledger. See the
[anonymous-terminal accounting audit](audits/2026-10-30-hosted-anonymous-terminal-accounting.md).

## 2026-10-30 — PR #77 independent retry and receipt-disposition hard cut (beta.24 candidate)

**Retryable is not a dispatch grant.** A Tool Handler's
`NewRetryableExecutionError` no longer authorizes another physical
Tool/Middleware invocation by itself. The previous two-attempt default
could duplicate an already-committed remote operation in the *same*
logical Tool execution, before any restart. An explicit original-Call-ID
`ReceiptDispositionRejected` no-effect result, paired with the typed
retryable error (for example, `tools.RetryableNoEffectResult(callID, err)`),
is required before each bounded physical retry. Unknown outcomes
retain the Agent `ToolDispatchID`. A shared Tool budget may deny a second
same-ID attempt while its first dispatched reservation remains Held;
no speculative quota reset or synthetic second effect permit is introduced.

**Closed Tool terminal receipt statuses.** Success results now accept only
`read`, `committed` and `pending`. An explicit `rejected` is valid
*only* alongside a trusted typed model-correctable or retryable no-effect
error with the exact original Call ID. Unknown, missing, unrelated, or
error-free `rejected` dispositions cannot be treated as successful
completion or budget settlement. A malformed receipt leaves a
dispatched Tool unresolved for trusted read-only reconciliation.

**Migration:** Any custom Tool relying on a vendor-specific receipt
disposition or bare `RetryableExecutionError` must update to the closed
four-state receipt contract. Do not introduce a compatibility map from
arbitrary vendor strings, relax Call-ID matching, or automatically
reexecute old pending Tool identities. No new SQL Schema, Kernel
execution state, second Tool ledger or retry permit is introduced.
See [independent PR #77 correction audit](audits/2026-10-30-pr77-independent-tool-retry-disposition.md).

## 2026-10-30 — Uniform native Tool effect intent and original-ID receipts (beta.24 candidate)

**Breaking Tool crash contract:** The direct Agent (without `RunExecution`)
no longer treats a Tool Handler invocation as safe for automatic re-entry
after a crash or an unknown return. All modes now persist `ToolDispatchID`
before any physical Tool/Middleware dispatch and require the exact original
`Call.ID` and terminal receipt before clearing it. Unexpected, malformed or
mismatched terminal receipts and pending child/external outcomes remain
blocked for trusted read-only reconciliation. `RunExecution` remains optional
only for Store execution Epoch/lease ownership, not for Tool intent safety.

**Breaking correctable Tool errors:** A bare `RecoverableCallError` returned
after Tool/Middleware dispatch is **not proof** that the external Tool did
nothing; it now returns `agent.ErrToolOutcomeUnknown` with the original
intent retained. Only an exact-ID, trusted `ReceiptDispositionRejected`
terminal result, alongside the correctable error, may request another Model
step. Use `tools.RecoverableNoEffectResult(callID, err)` only from a Host
Handler that has proven no external effect; it cannot be used after
unverified remote calls, timeouts or cancellations. Pure argument JSON
schema rejections before the physical Tool boundary remain correctable.
Host Tool adapters must update their result production instead of keeping
an implicit error-only no-effect compatibility path.

**Durable budget safety:** A previously `Dispatched + Held` Tool budget
reservation is not a grant to invoke the Handler again, even with the same
Tool Call ID. The pending reservation stays held until verified receipt
settlement. Capability Tool `Receipt.ExecutionID` now uses the original
parent Call ID, not the child Harness Invocation ID. The child identity
remains in the Tool JSON response. Built-in Capability/Delegation verifiers
are read-only; the budget verifier composes exact CallID settlement without
re-entering the Tool. All old caller assumptions must be updated.

**Migration:** Drain/quarantine any pre-hard-cut in-flight Tool effect that
could lack an intent and trustworthy receipt; do not manufacture an old
`ToolDispatchID` or retry using a new physical Tool ID. Published beta.23
tags remain immutable. No SQL DDL, Schema version, compatibility bridge,
generic FeatureDriver or alternate effect ledger is introduced.
See [ADR 0013](adr/0013-uniform-tool-effect-intent-and-receipts.md).

## 2026-10-30 — Application child post-claim ancestor fence (beta.24 candidate)

**Independent PR #76 review correction:** In contrast to Team, Workflow or Agent,
a Host-only Application capability does not have a Kernel Run and does not
pass through the generic physical Feature dispatch grant. Consequently its
parent-liveness check before `RetryInvocation` CAS was insufficient: the
parent could terminate after the new Attempt was persisted, or after the
Application's `Accepted -> Running` claim was committed, yet the Host
Executor callback still ran under the stale child.

The Application effect boundary now checks exact parent Item/Invocation/
Kernel ancestry immediately before `Accepted -> Running` and **again after**
that claim, immediately before calling `ExecuteApplicationCapability`.
A pre-claim rejection leaves the original Accepted Attempt untouched;
a post-claim rejection has affirmative proof that no Host callback was
invoked, records that claimed Attempt as Failed with a no-effect cause,
and does not fabricate a business receipt or reissue an effect.

Two deterministic interleavings, paused after Retry Attempt CAS and
after Application effect-claim CAS respectively, reproduce incorrect
physical dispatch on the initial PR Head and pass with the correction.
The post-claim, pre-callback check still cannot be atomic with an unrelated
Kernel parent completing a moment later; Host policy must retain the
already documented cancellation and reconciliation boundaries. No new
Application protocol/SQL schema/Kernel status is introduced.

## 2026-10-30 — Child retry parent liveness before Attempt CAS (beta.24 candidate)

**Correction:** A failed/cancelled child `RetryInvocation` can no longer
rotate its persisted `Attempt` / `ExecutionRefID` while its parent Kernel Run
has already terminated, even when the product-level Turn still says Running.
The exact Parent Item ancestry and owning Harness Invocations must also
remain live: a terminal intermediate parent invalidates a descendant retry.

Harness now validates that ancestry before Store `RetryInvocation`, not only
later inside its durable physical-dispatch callback. A known-dead parent
returns `harness.ErrConflict` without consuming an Attempt, creating an
unreachable Accepted Invocation, or issuing a new physical Run. The
existing **post-grant** ancestry fence still rejects parent cancellation
racing the preflight; this separate Kernel/Host Store read is not asserted
to be an atomic cross-database transaction.

Application capabilities are Host effects without a Kernel Run. Child
Application retries still validate their Host Invocation ancestors, but
are **not** required to load an imaginary Application Runtime Run. Existing
valid child Team/Workflow/Application retries retain their input, retry
identity and parent relation contracts. No new public Driver, synthetic
parent status, SQL DDL, Schema version or old-protocol fallback is added.

## 2026-10-30 — Frozen root retry execution identity (beta.24 candidate)

**Removed:** Harness top-level `RetryInvocation` no longer reconstructs a missing
frozen Actor or Kernel Thread from `Session.Actor` / `Session.HostThread`.
A Host Thread is a product-level identity, not permission to replace a
persisted Kernel Thread during a new physical Run attempt.

A retryable root Invocation (Agent, Team, GroupChat, Workflow or Application)
must have valid, matching `Input`/`InputHash` evidence and a nonempty, valid
Actor and Kernel Thread. Missing, malformed or mismatched frozen evidence
fails closed with `harness.ErrConflict` **before** Store `RetryInvocation`
rotates `ExecutionRefID` or reopens the Turn. The typed Feature dispatch path
checks the same frozen fields after the attempt is accepted. A historical
pre-hard-cut Invocation without that identity must be inspected and
drained/quarantined; it is not silently upgraded from the Session.

No new persisted fields, schema number, Session lookup or compatibility
migration is introduced. Current valid typed root retries retain their
existing deterministic Run identities and execution behavior.

## 2026-10-30 — Hosted Tool terminal receipts fail closed (beta.24 candidate)

**Removed:** The empty string Hosted Tool status is no longer a legacy terminal
receipt. `model.HostedToolTerminalStatus("")` now returns false. Only known
terminal states such as `completed`, `failed`, `error`, `cancelled` and
`canceled` certify an ended provider-hosted effect; unknown and blank values
are unfinished. Providers must send an explicit terminal status.

**Durable budget safety:** With a stable provider-owned Tool Call ID, an
unfinished fact keeps its existing held hosted Tool reservation; a later
matching explicit terminal receipt may settle it. If an unfinished Tool has
**no provider-owned Call ID**, automatic reconciliation is impossible.
Harness does not mint a fake remote ID or silently refund quota. It rejects
the attempted native accounting with `budget.ErrInvalidUsage`, suspends
the dispatched Model reservation as unresolved and retains the original
Host budget claim. Restart/retry cannot reissue that logical Model request.
This intentionally sacrifices automated token settlement for unidentified
native outcomes rather than fabricate a completion or spend quota twice.

**Host action:** Drain or explicitly quarantine pending unnamed/unknown native
Tool outcomes before upgrading. Adapt third-party Model clients to emit an
actual terminal status and stable Call IDs for asynchronous native work.
Historical receipts are not rewritten, no SQL migration/new ledger type or
replay bridge is introduced, and published beta.23 tags remain immutable.

## 2026-10-30 — Provider binding identity hard cut (beta.24 candidate)

**Named Provider binding:** Agent now freezes an opaque SHA-256
`bindingFingerprint` into the durable ModelInvocation and `requestHash`.
The unary `model.Client` interface is unchanged, but all named external
Providers must implement `model.RequestBindingFingerprinter` with a
deterministic, nonsecret lowercase SHA-256 fingerprint. A missing or malformed
proof rejects a new intent before any physical dispatch. A changed Provider
name or a changed/missing binding fingerprint rejects a persisted pending
invocation before claim, then again immediately before dispatch.

**Pre-dispatch admission race closure (PR #75 independent review):**
Revalidate the frozen Provider name and binding fingerprint inside the final
Model dispatch guard **after** ModelMiddleware, Hosted Tool discovery and shared
concurrency-permit waits, but before the physical Provider call. A changed
binding now returns the distinct recoverable
`agent.ErrProviderBindingMismatch` error, not the permanent
`agent.model_dispatch_invalid` terminal Run status used for malformed
post-intent requests. The committed Pending ModelInvocation, attempt identity
and lease remain intact: only restoration of the exact original trusted
binding (after its claim expires) or explicit quarantine may proceed.
This avoids a changed Host configuration both silently dispatching to the new
target and incorrectly terminalizing evidence needed for trusted recovery.

**Host Router/API break:** The standalone Router now requires a nonempty
`provider.Binding.Identity`; two-field bindings can no longer construct a
Router. OpenAI/Anthropic HMAC their actual Endpoint, authenticated identity,
wire protocol and selected configuration. A custom `HTTPClient` must supply
a Host-owned `Config.BindingScope`, rotated on any meaningful transport/policy
change. Arbitrary custom Clients cannot be introspected: the Host is responsible
for changing its explicit binding identity when the destination changes.

**Upgrade:** Existing pending ModelInvocations use the previous request-hash
format, without binding proof; they are intentionally **not accepted** for
redispatch. Stop old workers, inventory all pending Agent Runs, drain or
quarantine unknown remote outcomes, and do not fabricate fingerprints, reset
attempts or retry physical effects. Historical consumed receipts remain
readable. There is no SQL DDL, schema-number churn, old-hash fallback, or
dynamic Provider registry. An unnamed local Client has no external binding
attestation; production Provider-backed Clients must declare a name and proof.
Published beta.23 tags remain unchanged; beta.24 is still unreleased.

## 2026-10-30 — Exact approval checkpoint required (beta.24 candidate)

**Deleted:** A Turn-only Harness approval request is no longer authorized.
`harness.ResolveApprovalRequest.CheckpointID` must contain the exact pending
approval ID (1–128 non-whitespace-trimmed bytes). Missing/blank/oversized
values fail before any physical dispatch; a changed ID returns a conflict.
The HTTP v1 `ResolveHarnessApprovalRequest` now requires both `checkpointID`
and `decision`. The TypeScript call is
`harness.turns.resolveApproval(turnID, checkpointID, decision, comment?, options?)`.
There is no deprecated Go entry point or optional TypeScript argument.

**Persisted Agent state:** The old checkpoint-only approval inference in
`agent.approvalForPendingCall` is deleted. The exact
`pendingApproval` Tool-call/checkpoint/digest binding must already be
committed; a resolved older checkpoint cannot grant execution merely by
matching its Tool payload. Native Agent `ResolveApproval` retains the required
Kernel Revision CAS binding; delegated Subtask approvals already require an
explicit checkpoint ID and remain unchanged.

**Adoption:** Stop old workers and inventory all unfinished approval Runs,
Harness Turns and delegated Subtasks. Drain or explicitly quarantine older
pending approvals that lack `pendingApproval`; do not invent a binding, reuse
an unverified Tool decision, or automatically resume an uncertain Tool effect.
New clients must read the displayed current `checkpointID`, send it with the
approval and handle stale/replayed approval as Conflict. No SQL DDL, schema
version churn or compatibility bridge.

## 2026-10-30 — Explicit Harness Agent entry (beta.24 candidate)

**Removed:** `harness.Runner.Start(context.Context, StartRequest)` is no
longer a public default-Agent selector. The single supported explicit Agent
entry is `harness.Runner.StartAgentTurn(context.Context, StartRequest)`.
Typed Team/GroupChat/Workflow/Application entry points remain separate.
`SessionClient.Prompt` remains a deliberately Agent-specific convenience
handle, internally calling `StartAgentTurn`; no automatic intent classifier
or hidden capability router is installed in Kernel or Harness.

**Scope:** Callsites must choose their capability before committing a Turn.
Existing persisted `ExecutionClass`, `ModelInvocation`, cancellation intent,
feature grant and receipt fields are **not** changed or silently reclassified.
No compatibility alias or fallback exists. In-flight work follows the same
failure-closed recovery rules as beta.23.

## 2026-10-30 — Provider module extraction (beta.24 candidate)

**Removed:** `github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/provider`,
including `provider/openai`, `provider/anthropic` and the private HTTP
support package, is no longer part of Core. The source and public Router API
now live under `github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-provider`;
the example also moves to `go/agent-runtime-provider/examples/providers`.
The existing Harness task-agent example is isolated as a non-published nested
module, so the public Harness module no longer requires the Provider dependency.
There is no deprecated Go import, alias, re-export or fallback path.

**Host action:** Replace imports with the standalone module path and add the
Provider module dependency explicitly. Keep constructor-owned credentials and
Host egress policy. Core and Kernel remain vendor-neutral. The serialized
`model.Request`, `ModelInvocation`, and `ProviderReplay` format do not
change in this extraction. A Run committed to an unavailable Provider or a
changed route must continue to fail closed; do not silently select another
Provider or retry an uncertain Tool/Model effect.

**Release:** Existing beta.23 tags are immutable, so the new eleven-module
source cohort and TypeScript client target beta.24. This is a prerelease
candidate, **not** proof that the new module/version is remotely installable.
Before deployment, stop and inventory in-flight Runs, drain/quarantine
unreplayable ones, and require clean external consumer, recovery and full CI
evidence. No new SQL DDL, Kernel state or migration bridge is introduced.

## 2026-10-29 — PR #72 second independent admission correction: Context and native Start preflight

**Context recovery:** Once the frozen Turn and its root Invocation are committed, a failed Context rebuild/read **before any physical dispatch grant** is a request-local error, not authority to mark that shared Turn `failed`. The same applies to the first Start and to replayed direct Agent, Team, Workflow, GroupChat and Application roots. Other workers may be preparing the *same immutable admission* concurrently; a transient Context Store failure must not destroy their execution. The persisted Turn remains `accepted` (or at its independently committed status), so an authorized caller may retry with the **identical frozen request**. A changed ContextSeed/admission still conflicts; genuinely unknown physical effects remain fenced. Operators may explicitly inspect/cancel an admission that is permanently misconfigured, rather than relying on a failed read to fabricate a terminal execution. No new context state, lease or compatibility path is added.

**Native Agent zero-effect proof:** The first-party Agent now prepares/validates its Start state *before entering any Run Middleware or Kernel Create*. This is a breaking ordering clarification: OutputContract capability inspection, selected Tool discovery/validation and allowance/limit checks occur before Run Middleware. Capability and catalog lookup implementations at that boundary **must be read-only**; they are not a business-effect dispatch. A direct failure at this boundary returns a private `agent.IsNativeStartNoEffect(err)` proof while preserving the original cause under `errors.Is/As`. Only the exact `*agent.Runner`, for a Harness physical `start`/`start-retry` grant, may consume this direct proof and write a bounded durable grant-completion Item; then and only then may it project the native no-effect failure. A Run Middleware may not manufacture this proof: any private native error forwarded after Middleware is wrapped and rejected by the exact-type gate. Arbitrary Model/Tool effects, Kernel Create errors (including a committed Create with a lost ACK), a missing or late grant receipt, custom Features/Agents and generic `ErrInvalidRequest`/`ErrConflict` are **not** proof of no effect. Existing custom Feature/Agent zero-effect behavior still requires `harness.FeatureStartNoEffect(cause)` under its explicit host contract; this public marker is **not accepted** for a concrete native `*agent.Runner` Start, because its Run Middleware may already have performed effects. Native Agent Start recognizes only its direct private pre-middleware proof.

**Proof and rollout:** `TestPR72DirectStartContextReplayReadFailureCannotTerminalizeOriginal`, `TestPR72WorkflowStartContextReplayReadFailureCannotTerminalizeOriginal`, `TestPR72OriginalContextReadFailureLeavesRetryableAdmission`, `TestRealPostgresPR72ConcurrentStartContextFailureDoesNotTerminalizeOriginal` (two real SQL handles), `TestPR72NativeAgentPreCreateInputErrorRetiresGrant`, `TestPR72NativeAgentNoEffectReceiptLostACKDoesNotInferFailure`, and native Agent tests for direct error provenance, malicious Middleware forwarding, invalid-input Middleware bypass and post-Create ACK loss. Before deploying the next unreleased Beta, inspect incomplete Turns and unresolved physical grants; do not reset uncertainty or synthesize a completion receipt. These changes reuse existing immutable Items and CAS without SQL DDL, Schema version churn, old-protocol shims or exactly-once claims.

## 2026-10-29 — PR #72 physical Start/retry and public diagnostics hard cut

**Feature Start outcome protocol:** A Start/Start-replay or typed child/retry that returns no authoritative Kernel Run snapshot can no longer change an admitted Turn/Invocation to `failed` merely because its physical callback returned an error, including `kernel.ErrConflict`. The original immutable physical-dispatch grant and `ExecutionRefID` remain the authority for reconciliation; a concurrent identical request may return `ErrConflict` without terminalizing the original executor. For a callback that has already entered physical execution, an unknown result returns `harness.ErrExecutionOutcomeUnknown` (HTTP 409 `harness.execution_outcome_unknown`), without disclosing the upstream error. There is no generic automatic remote Start retry.

**Explicit no-effect exception (breaking for custom Features):** Hosts that can prove their Feature `StartRun` created **no** Kernel Run and dispatched **no** external effect must return `harness.FeatureStartNoEffect(cause)`. Only after the existing dispatch-grant completion receipt has committed may Harness convert that no-effect result to a failed, explicitly retryable Invocation. A generic Feature error or a lost completion receipt must remain unresolved; do not use the no-effect marker for timeouts or outcome-unknown remote callbacks. Failure projection now competes atomically with a later physical dispatch grant on the same Turn/Invocation, on both Memory and PostgreSQL Stores. A root `RetryInvocation` also checks unresolved descendant dispatches before changing its identity. An unverified pending grant blocks `RetryInvocation` identity rotation, even for preexisting malformed `failed` Invocations. Manual reconciliation must preserve the original Run identity until its physical outcome is authoritatively known.

**Completion deadline and public projection:** Physical dispatch-grant completion receipts use an independent, **5-second bounded** Context after the caller disconnects. A timed-out/lost acknowledgment is **not** proof that the completion Item failed to commit; continue from the persisted Item, never blindly redispatch. Diagnostic Timeline Item payloads retain the internal Kernel IDs for Store arbitration, but public full-turn, paged `/items`, and Turn Feed projections now recursively strip `runID`, `physicalRunID`, and `executionRefID` fields (case and separator insensitive). No new SQL tables, schema numbers, parallel scheduler, backwards-compatibility bridge, or changes to published Beta tags are introduced. In-flight work from the previous unmerged candidate must be audited before attempting reconciliation.

**Verification:** `TestPR72ConcurrentStartReplayDoesNotTerminalizeActiveDispatch`, `TestPR72AmbiguousChildStartKeepsOriginalIdentityAndGrant`, `TestPR72ProvenNoEffectFailureCannotTerminateNewDispatch`, `TestPR72DispatchCompletionUsesBoundedIndependentContext`, the Memory/SQL `TestPR72RetryCASPreservesPendingPhysicalExecutionInMemoryAndSQL`, real PostgreSQL cross-connection `TestRealPostgresPR72PendingGrantPreventsFailureAndRetryAcrossConnections`, and HTTP Timeline/Feed redaction tests. Full race and real PostgreSQL/Redis integration are required release gates.

## 2026-10-25 — Harness admission and Application capability recovery hard cut

**Breaking admission contract:** Each new Harness Turn now seals an `AdmissionHash` into its immutable `ConfigSnapshot` and therefore its existing `ConfigSnapshotID` / Turn identity. The hash covers the normalized host Turn identity, Actor/Thread, RequestID/Goal, required/initial Tool selection, ContextSeed including its source content, host input/output message binding, CallAllowance, AutoAllowance, **the selected root execution class/capability/version and its frozen typed Invocation input hash**. Team/Workflow/GroupChat/Application input and cross-capability replay are rejected before the Turn can accept a different root. A retry that changes any frozen field returns `harness.ErrConflict` **before** Agent/Capability dispatch. The actual execution request is cloned during freezing; mutation of caller-owned pointers cannot change it afterwards. The raw ContextSeed is **not** persisted in ConfigSnapshot: only its hash and the two host message references are retained for recovery.

**Application effect safety:** An Application Invocation must win its one-time `accepted` → `running` Store revision CAS before `ExecuteApplicationCapability`. All session reads required to dispatch now precede that CAS. A cancellation may win while an Invocation is still `accepted`, but `Cancel`/child cancellation on an already-`running` Application fails with `ErrApplicationOutcomeUnknown`; it must not claim the effect was stopped or cancel the shared ledger prematurely. An already-running Invocation is **not** retried by `StartApplicationTurn`, `StartApplicationInvocation`, `Refresh`, `ResumeInvocation`, or `RetryInvocation`. When the external outcome is uncertain (including a generic executor error or lost completion commit), the Invocation remains `running` and returns `harness.ErrApplicationOutcomeUnknown`. HTTP projects this as 409 `harness.application_outcome_unknown` without exposing the Host error. The optional `harness.ApplicationCapabilityReconciler` may **read-only** verify the frozen Invocation/ExecutionRefID and return a known result; false/failed reconciliation stays blocked. Only an error explicitly wrapping `harness.ErrApplicationNoEffect` certifies that the Host definitely dispatched no effect, permitting the existing explicit failed-Invocation retry protocol. Do not wrap that sentinel for a timeout or ambiguous result.

**Recovery and reads:** Harness `Refresh`/admitted `Start`/`ResumeTurn` now repair deterministic host-message, Invocation, Context, terminal Run and Turn Item projections from previously committed facts. Repair must never re-enter Model/Tool/Application execution just to recreate Items. `Refresh` on an `accepted` Application Invocation is projection-only; on `running` it may invoke the explicitly read-only reconciler but never the executor. A repaired terminal Run may republish a missing retained TurnFeed terminal event (replay deduplication is best effort, not exactly-once transport). `Runner.LoadState`/`SessionClient.LoadState` are bounded read-only Session/Turn/config views; `Runner.ListTimeline`/`SessionClient.Timeline` use cursor paging (1–500 Items). Existing complete `Load` and `Refresh` remain explicit full-history projections, not compatibility shims. HTTP adds `GET /harness/turns/{turnID}/state` and bounded `GET /harness/turns/{turnID}/items?afterSeq=&limit=` (1–500). The TypeScript client exposes `harness.turns.state` and `harness.turns.items`. The `state` endpoint exposes **committed Harness status**, not proof that a host-bound output was finally acknowledged; use the full `get` endpoint where that distinction matters. Nonterminal Harness feed subscriptions now authorize without scanning complete Timeline Items. `LoadState` reports persisted Harness status and does not silently synchronize an independently advanced Kernel Run.

**Interaction business callback and cancellation hard cut (2026-10-26):** A durably resolved Interaction grants its external `InteractionResponseHandler` callback via the existing Invocation revision CAS (`waiting_input` → `running`) after preflight reads, across Application, Agent, Team and Workflow owners. An unverified resolved callback claim is authoritative independently of the parent Turn status (`waiting_input` **or** `running`). `Refresh`, `ResumeTurn`, Feature replay, child synchronization and all three cancellation entrypoints (`Cancel`, `CancelInvocation`, `CancelSubtask`) must respect that claim before allowing another Runtime effect or changing shared budget. Cancellation of waiting Interaction owners competes for the *same* Invocation revision: if cancellation wins, the callback cannot dispatch; if the callback wins before its physical effect is verified, cancellation returns `ErrConflict` (or `ErrApplicationOutcomeUnknown` for the original in-flight Application executor). Once verified, cancellation may proceed through the normal Runtime CAS. The Host callback or positive read-only reconciler persists a deterministic `ItemDiagnostic` success receipt *before* continuing Runtime execution; it is not a separate execution state machine or a claim that the Kernel continuation finished. A callback with an uncertain external result retains its durable dispatch claim and blocks **every** additional dispatch, including concurrent identical response replay; the API returns 409 `harness.interaction_outcome_unknown` until host reconciliation. Only an error wrapping `ErrInteractionNoEffect` (host proves **no external effect** was dispatched) allows a CAS back to `waiting_input` and an explicit safe retry. Hosts must still enforce idempotency by Interaction ID for their own effect/reconciliation boundary. After an ambiguous callback or a crash between host success and Harness completion, the host explicitly calls `Runner.ReconcileInteraction(ctx, turnID, interactionID)` with the optional `InteractionResponseReconciler` port. The reconciler is **read-only** and may return `known=true` with verified OutputRefs only after externally confirming success; otherwise the Invocation remains `running` and recovery fails closed with `ErrInteractionOutcomeUnknown`. Only the subsequently authorized Runtime continuation may run; the physical business handler is never replayed. `CancelSubtask` now checks the same Invocation execution claim before mutating budget or cancelling its Run, including a fail-closed fallback for related Runs without a standalone Harness Invocation. The completed Interaction itself is not a physical exactly-once receipt. The process-local post-callback success witness permits that same call stack to finish Runtime projection without allowing unrelated Refresh or retry calls to infer success. This changes the observable transient Invocation status from `waiting_input` to `running` after response acceptance; clients must not interpret it as resumed model execution while Turn remains waiting.

**Runtime continuation single-dispatch correction (2026-10-26):** A verified Interaction business receipt does **not** itself authorize re-entering Agent/Team/Workflow. The first caller atomically inserts a second, distinct deterministic `ItemDiagnostic` continuation-claim fact using the existing Harness Store's unique Item identity. If that claim already exists, `ReconcileInteraction` fails closed with `ErrInteractionOutcomeUnknown` unless the authoritative Kernel Run is already terminal and can be read-only projected. Sequential/concurrent positive host reconciliations may no longer invoke the same Runtime continuation twice; a lost or ambiguous continuation outcome must be reconciled against the Kernel Run/Feature-owned execution facts, not retried merely because the host business callback succeeded. Ordinary replay of an older resolved Workflow Interaction remains observational when a newer wait is active; an accepted response lacking verified business evidence cannot be acknowledged as completed. This is an append-only protocol change using existing Timeline Items and Kernel execution protections, **not** a new SQL table or parallel scheduler. Do not automatically replay unfinished Turns created by the earlier unmerged candidate without inspecting their callback/continuation evidence.

**Recursive cancellation hard cut (2026-10-26):** Before cancelling an Invocation or Subtask, Harness traverses all known RunRelation descendants and their persisted Invocation identities, then follows Item-parent ancestry for Application children that have no RunRelation. It rejects cancellation before touching Runtime or budget if any affected response handler has an unverified `running` claim or any affected Application executor is still `running`. Top-level `Cancel` also refuses uncertain child Application physical effects. Where complete ownership cannot be proven, cancellation fails closed for outstanding unknown Interaction effects in the Turn. This read-only preflight uses existing Store CAS for waiting Invocation cancellation; it is not an atomic cross-store transaction spanning Kernel, Harness and external business systems.

**Cancellation admission and continuation completion hard cut (2026-10-28):** Root, Invocation and Subtask cancellation first performs **read-only** effect inspection, atomically persists a Turn-scoped cancellation-intent `ItemDiagnostic`, then repeats effect inspection and competes for existing waiting-Invocation CAS before touching physical Runtime/remote cleanup or budget. Until a corresponding completion Item commits, Memory and PostgreSQL/SQLite Harness Stores reject *new* Invocation creation, Interaction creation/resolution, dispatch-grant transitions to `running` and retry attempts; these operations serialize with cancellation-intent insertion on the same Turn lock. This is deliberately a Turn-wide admission hold during the cancellation window, even for an otherwise unrelated new sibling; existing independent sibling cleanup is still permitted when effect ownership is proven. A definitive pre-effect rejection closes a fresh intent. A failed/unknown physical cancellation retains it fail-closed. A retry may adopt only the same scope with a **confirmed cancelled Kernel root Run** to finish descendant cleanup. A crash before that confirmation requires operator reconciliation rather than automatic re-dispatch. All evidence uses existing immutable Timeline Items; there is no new SQL DDL, execution state machine or compatibility bridge.

The continuation-claim Item is now separate from a persisted completion Item, written only after the single elected Agent/Team/Workflow continuation returned successfully. `ResumeTurn`, `ResumeInvocation`, typed Feature replay and the central resumer check the same outstanding continuation grant: only the original confirmed callback stack may enter its owned dispatch; other callers get `ErrInteractionOutcomeUnknown` rather than call Resume again. An old `ResolveInteraction` replay with a claim but no committed continuation completion, newer durable wait or terminal owner status no longer fabricates success from two `running` statuses. An interrupted claim with no authoritative progress is intentionally blocked for manual Kernel/Feature reconciliation; this changes replay behavior for incomplete pre-stable Turns and must not be bridged to the older permissive flow.

**Physical Start/Resume dispatch vs cancellation (2026-10-29):** Turn-wide cancellation admission alone is not enough: an already-`accepted` child may still be about to call `StartRun`, or a `running` Agent/Team/Workflow may invoke `Resume` with no Harness Invocation-status change. Harness now commits a physical dispatch grant as a unique `ItemDiagnostic` on the existing Turn Store boundary **before** a typed Agent, Team, GroupChat, Workflow Start/Resume, retry, or Workflow Wait-resume call. The same Store lock/transaction that creates cancellation intents rejects a fresh physical grant when cancellation is active, the Turn/Invocation is terminal, or the Invocation has an unfinished grant. Root and nested child Starts also verify the parent's persisted Item ancestry and Kernel Run authority *after* acquiring the grant; a child already accepted before its Team parent's cancellation may not physically create a new Run afterwards. Cancellation preflight inspects outstanding grants: an unresolved `Resume` or a `Start` without a persisted Kernel Run fails closed, while a `Start` whose Kernel Run already exists can be cancelled under Kernel's own CAS/epoch fencing. Grants remain open on ambiguous physical outcomes and require operator recovery. A returned authoritative Run snapshot or an explicit post-grant parent-admission rejection can close them; a generic Feature error (even one wrapping `kernel.ErrConflict` or `kernel.ErrNotFound`) **without a Kernel snapshot** is not no-effect evidence and must retain the grant. A crashed first-party Agent Start may leave an unfinished grant **after** its Kernel Run already acquired a sticky Execution Epoch. In that narrow case, and only for the concrete native Agent Runner on an execution-fenced Kernel Store, recovery delegates directly to the Kernel's authoritative `AcquireExecution` / lease / Epoch checks rather than waiting for a second Harness grant. While the old lease is live, Resume returns the native execution conflict without effects; after expiry, an Epoch takeover can continue the same frozen Run and then settle the orphaned Start grant. No custom or unleased Agent gets this recovery path. The Kernel CAS/epoch must arbitrate a concurrent cancellation. The grant/receipt Items are durable diagnostic Timeline facts, not extra Feature executions or a parallel scheduler.

**Observable breaking behavior:** A concurrent replay of an in-flight `StartRun` no longer interprets a still-running physical dispatch as permission for a second `Resume`, even if its Kernel Run already exists; it returns `ErrConflict` until the first physical call settles. Cancelling an `accepted` Invocation while its original `StartRun` has not yet created any Kernel Run likewise returns conflict instead of claiming an effect was stopped. Once a native Run exists, Kernel control can cancel it; a custom Feature must honor Kernel terminal/epoch fencing before any subsequent physical work. Custom Harness `Store.AppendItem` implementations MUST enforce these same Turn-serialized dispatch/cancellation rules (no compatibility bridge). A `RuntimeCanceller` may return `kernel.ErrConflict` only as proof that it performed **no remote cleanup at all**; remote-outcome-unknown errors must not be mislabeled as CAS conflict. An exhausted no-effect cancellation can retire its own intent and be retried only when authoritative Kernel state is still `running`, with no shared-budget mutation or Interaction side effect. Otherwise the intent stays fail-closed. These are breaking changes to the unpublished execution contract, **without new SQL DDL, migrations, or version-number churn**.

**Approval and allowance control arbitration (2026-10-29):** A pending Harness cancellation intent now also fences `ResolveApproval`, `ResolveSubtaskApproval` and `GrantCallAllowance`. These operations must acquire the same persisted physical-dispatch grant as Agent/Team/Workflow Start/Resume **before** they may commit an approval resume or Kernel budget-allowance wakeup. Grant creation serializes with cancellation intent in the existing Turn Store; an approval or allowance request denied by this guard must not issue a Model/Tool call or mutate a paused Kernel Run into `running`. For delegated Subtask Agents without their own Harness Invocation, the grant belongs to the existing root Invocation and its payload includes the exact physical child Run ID, so cancelling that Subtask also checks the outstanding child-specific grant. A missing/ambiguous physical callback result remains fail-closed; a verified matching Kernel snapshot closes its grant. No legacy control bypass, new SQL table or schema version is retained.

**Go SDK allowance validation correction (2026-10-29):** `Runner.GrantCallAllowance` now rejects negative Model/Tool increments and the zero/zero increment with `ErrInvalidRequest` **before** committing a physical-dispatch grant. This matches the native Agent and HTTP syntax guard. A malformed Go SDK request no longer leaves an unresolved dispatch Item that blocks a later valid allowance or operator cancellation. A genuine ambiguous physical callback remains fail-closed; no previous incomplete grant is automatically cleared and no persisted schema/version changes.

**Native Agent control pre-dispatch recovery (2026-10-29):** The first-party `agent.Runner` now marks failures before its `ResolveApproval` Run-middleware boundary or `GrantCallAllowance` Kernel `ApplyControl` boundary with a private native control proof that matches `agent.ErrControlNoEffect` via `errors.Is` while retaining the underlying cause. Read-only Kernel/Agent State-load errors, stale revisions, and definitive preflight rejections have **not** executed the current control attempt. Only the Harness physical-dispatch wrapper for those three native Agent control phases (`ResolveApproval`, delegated `ResolveSubtaskApproval`, and `GrantCallAllowance`) may consume this proof, and **only** when its Agent is the concrete first-party `*agent.Runner`; it commits a deterministic completion Item for the same dispatch grant. Harness requires the **direct private proof type** (checked through `agent.IsNativeControlNoEffect`), not merely a wrapped or returned public sentinel. A custom Agent adapter cannot forge that type, including by wrapping `*agent.Runner`; Host Run middleware returning `ErrControlNoEffect` cannot grant itself authority either. Failures after entering Run middleware/approval resolution or `ApplyControl`, including an uncertain CAS reply after commit, are not certified and remain fail-closed. A failed Harness completion-receipt write also leaves the grant unresolved. A crash after a successful no-effect receipt is committed can safely resume from a new PostgreSQL connection/process; a crash before that receipt commits remains unknown and must be reconciled, never automatically retried. No change to Harness/Kernel SQL schema, no independent execution state, no generic error-based release.

**Kernel control pre-Store no-effect proof (2026-10-29):** A valid native `GrantCallAllowance` could acquire a durable Harness dispatch grant and then fail when `Kernel.ApplyControl` reloaded the Run *before* entering `Store.ApplyControl`. The Kernel was unchanged, but the missing proof left both retry and operator cancellation blocked. `Kernel.ApplyControl` now returns a private direct no-effect error for failures strictly before entering the write-capable Store method: the initial read, revision check, pure mutation/control validation, and unsupported-store guard. `kernel.IsControlNoEffect(err)` recognizes only that direct Kernel-issued proof, preserving the underlying error for `errors.Is`/diagnostics. Native Agent allowance control promotes the proof to its existing private `agent.ErrControlNoEffect` result, allowing Harness to commit the existing dispatch-completion Item. Every error returned by `Store.ApplyControl` or fallback `Store.Apply` is instead wrapped as outcome-unknown (with its original `errors.Is` cause preserved), even if the Store forwards another Kernel operation's no-effect proof. A Store-side CAS conflict, committed-but-lost reply, failed Harness completion receipt, or crash before the completion receipt remains fail-closed. No new persistence object, SQL schema, fallback, or general effect reconciliation mechanism was introduced.

**No-effect child cancellation retries (2026-10-29):** `CancelInvocation` and `CancelSubtask` now apply the same carefully bounded no-effect cancellation release as root `Cancel`: an exhausted sequence of `kernel.ErrConflict` from a `RuntimeCanceller` may retire its own intent only if the target Kernel Run remains `running`, the Turn has no shared-budget ledger or Interaction mutation, and the error came from the **target** cancellation before any descendant cleanup. A failed Subtask attempt retains its historical requested/failed Timeline facts but may safely retry physical cancellation after the intent is closed. A descendant cleanup conflict after other effects, a remote-effect-unknown result or a changed budget remains blocked; a custom `RuntimeCanceller` must reserve `kernel.ErrConflict` for effects it can prove did not occur.

**Native cancellation no-effect recovery (2026-10-29):** The root `Cancel`, child `CancelInvocation` and `CancelSubtask` now recognize an exact `kernel.IsControlNoEffect` result **only** from a concrete native `*kernel.Runtime` canceller. The same existing cancellation-intent Item is retired after authoritative verification that the target Run still has a recognized nonterminal status (`running`, `paused_budget`, or `waiting_input`), no shared budget ledger or Interaction mutation exists, and the failure was in the target cancellation rather than descendant cleanup. A native pre-Store revision conflict may retry within the existing bounded loop and keeps its direct proof if all retries exhaust. Conversely a native `Store.ApplyControl` error (including a wrapped `kernel.ErrConflict`, even after a committed-but-unacknowledged CAS) is **never** an automatic no-effect retry or cancellation-intent release. Custom `RuntimeCanceller` implementations retain their preexisting `kernel.ErrConflict` no-external-cleanup contract and `running`-only recovery scope. A failed intent completion write, partial business callback, budget revocation, descendant cleanup or unknown remote result stays fenced. No new SQL schema, version, migration, scheduler or compatibility bridge.

**Native Cancel entry preflight no-effect correction (2026-10-29):** Cancellation can fail *before* `Kernel.ApplyControl`: the Harness `cancelRuntimeRun` reads the target Run, then `Kernel.Cancel` reads and checks its revision. Previously a transient error at either read, or a stale revision rejected at this pre-control stage, left an otherwise unchanged `running`/`paused_budget`/`waiting_input` Run behind a permanently unresolved cancellation intent. Now the concrete native `*kernel.Runtime` canceller returns its existing **direct private** Kernel pre-Store no-effect proof for its own read/revision rejection. Harness also mints an **unexported direct** `cancellationReadNoEffect` proof strictly for its first read failure before invoking the native Canceller. These two proofs may retire the same immutable cancellation intent only after the existing budget-ledger and Interaction no-mutation checks, authoritative nonterminal Run validation, and successful durable completion Item. A genuinely concurrent Kernel revision advance causes a bounded safe retry without reissuing a physical Store CAS. The first Harness read proof is not a Kernel proof; neither proof is issued for a Store CAS response or wrapped remote side effect. Custom cancellers keep their previous no-external-cleanup `kernel.ErrConflict` contract and running-only release rule. A proven root/child/subtask cancellation preflight error can be retried using the existing protocol; an uncertain Store error, partially revoked budget/Interaction, failed completion Item, or descendant cleanup error remains fail-closed. No new DB schema, scheduler, compatibility bridge or version churn.

**Cancellation request-context recovery (2026-10-29):** A caller can disconnect or time out after Harness persists a cancellation intent but before native `Kernel.Cancel` enters a write-capable Store CAS. Although the native Kernel/Harness then provides a direct no-effect proof, using the same cancelled request Context for budget-ledger, Host Interaction, and authoritative Kernel Run reads left the persisted cancellation intent permanently unresolved. `releaseNoEffectCancellation` now uses `context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)` only **after** the existing exact no-effect proof gate. The single bounded recovery Context covers **all** budget, Interaction, Kernel status and durable intent-completion checks. A cancelled request can therefore return its original `context.Canceled` error after safely closing a proven no-effect intent; a later authorized request may retry without reentering any unknown effect. A recovery timeout (including an expired deadline after a Store returns a late snapshot), rejected/failed verification, or failed receipt append retains the intent. A Store CAS response is still outcome-unknown, even if the client disconnects after a committed CAS; custom RuntimeCanceller proof, partial budget/Interaction cleanup and descendant uncertainty remain unchanged. No SQL schema or state version changes, recovery daemon, or compatibility path were added.

**Custom Canceller pre-dispatch read recovery (2026-10-29):** The Harness's own `cancelRuntimeRun` Kernel `Load` occurs **before any** `RuntimeCanceller.Cancel` callback, regardless of its concrete implementation. Previously that read failure produced the private `cancellationReadNoEffect` proof only when `Cancellation` was exactly `*kernel.Runtime`, and the common intent-release gate likewise excluded custom cancellers, leaving a permanent cancellation hold after a request disconnect despite zero custom calls or control CAS. The Harness now mints its **direct private** pre-dispatch proof for every Canceller, and the shared release gate recognizes this proof independently of the callback type. It still requires bounded, independent verification of the Run's nonterminal status, absence of shared-budget/Interaction mutations, and a durable intent-completion receipt. A custom Canceller's **returned** errors remain governed by its old contract: only `kernel.ErrConflict` certifies no remote cleanup, and safe release after its callback is limited to `running`. Arbitrary `context.Canceled`, wrapped Kernel proof, lost Store ACK, partial Host mutation, or remote-outcome-unknown after the callback cannot release the intent. No SQL schema, version change, bridge or new state machine.

**Cancellation post-intent Host CAS boundary (2026-10-29):** The post-intent `cancelPreflightWithIntent` claim performs a second read-only inspection and may also cancel waiting Host Invocations via `Store.UpdateInvocation` CAS. Previously any claim error on a newly committed cancellation intent automatically wrote a completion Item, even if a Host Invocation cancellation CAS had already committed and only its reply was lost. This permitted other admissions despite a partially cancelled Host Interaction and a still-running Kernel Run. The claim now explicitly marks its **first Host write-capable Store attempt before calling `UpdateInvocation`**, including root, child Invocation, and Subtask cancellation. A failed claim can retire its own fresh intent only when no Host CAS has been attempted. Once a write-capable Host CAS was entered, even `ErrConflict` or an unknown/lost reply retains the cancellation fence for authoritative reconciliation. Post-intent *read-only* failures before any attempted Host CAS still retire the fresh intent, preserving safe retry. Physical Kernel cancellation, shared budget changes and partial descendant cleanup continue to fail closed. No schema/DDL change, compatibility bridge, additional state machine or version churn.

**Bounded cancellation intent settlement (2026-10-29):** Cancellation intent completion was previously appended on an unbounded `context.WithoutCancel(ctx)` in the read-only post-intent claim rejection and in the successful `Cancel`, `CancelInvocation` and `CancelSubtask` deferred completion paths. `CancelSubtask` also recorded a failed Subtask fact using an unbounded detached Context. A client disconnect or SQL Turn-row lock could therefore hold these writes indefinitely, and Host Stores requiring deadline-bound writes could strand cancellation recovery even when no physical effect occurred. The existing **5-second** recovery bound now applies to all such completion and failure-fact writes through one private `cancellationSettlementContext`. The write is detached from the caller cancellation but has its own deadline; the caller receives an error if the Store fails or the deadline expires, even if an adapter returns a late success. A timed-out or lost completion acknowledgement does **not** certify whether its immutable receipt committed; only the durable Item itself resolves admission. A physical cancellation, Host CAS, shared-budget or descendant outcome that was unknown remains fail-closed, and no automatic redispatch, schema migration or compatibility bridge was added.

**Host output and terminal Feed recovery (2026-10-26):** Application completion and cancellation now follow the same `FinalizeHostOutput` protocol as Agent: no terminal Feed event and no terminal assistant-message Item until the host-bound assistant output has been durably acknowledged. Repeated `FinalizeHostOutput` repairs a lost notification after the output Item has already committed. Terminal notification deduplication checks **all retained Feed pages**, serialized across Runners sharing a `TurnFeed`; it is still best-effort across different processes. When the replay cursor has expired, publication locates the earliest readable suffix and scans retained events (if any) before emitting the missing terminal notification. A completely expired prefix cannot prove that no earlier terminal event ever existed, so delivery remains at-least-once, not exactly-once. Clients must tolerate replay or restore from an authoritative terminal Snapshot.

**Persisted records / rollout:** The new fields live in the existing JSON ConfigSnapshot payload; there is no SQL DDL, new schema number, synthetic state machine or backwards-compatible admission bridge. Existing incomplete Turns without `AdmissionHash`, including old child/interaction/delegation paths, cannot prove the new frozen start identity and must not be redispatched automatically. In-flight Turns created by the previous unmerged candidate also lack the newly bound root-typed intent and must be drained or isolated before changing the candidate. Before rolling out a new prerelease, pause admissions, stop old Harness/continuation workers, inventory **all** nonterminal Turns and child Invocations, drain or explicitly isolate old work, and separately reconcile Application Invocations in `running` with an unverified host effect. Never manufacture a new hash, reset Invocation status or rerun an uncertain effect. Completed historical Turns can still be read but a new `Start` of an old Turn cannot be used to reinterpret its admission. Consumer, recovery, SQLite/PostgreSQL and effect-boundary tests remain release gates; published tags must not be replaced.

**Engineering evidence:** [Agent/Harness/Kernel four-stage correction audit](audits/2026-10-25-harness-hardcut-recovery.md).

## 2026-10-24 — OpenAI Responses assistant phases

**Breaking behavior:** Phased assistant responses now use their single `final_answer` for terminal normalized content and retain original `commentary`/`final_answer` message items for stateless replay. Unknown phases, mixed phased/unphased messages, duplicate final answers, commentary-only terminal output, and final-answer-plus-local-Tool output fail explicitly. There is no fallback to the former concatenation or to JSON extraction.

**Host upgrade:** Drain affected in-flight work before upgrading. If a persisted replay envelope's phases no longer project to its committed normalized content, reconcile or quarantine that Run through the existing host process; do not rewrite the frozen request, rehash old evidence, or automatically repeat committed Tools. Earlier messages whose phases were discarded cannot be reconstructed from normalized text alone.

**API and persistence:** No public Go symbols, HTTP fields, SQL migration, or schema-version change. Phased completed text turns can now carry the existing optional `ProviderReplay` envelope. Native streaming deltas remain progress; terminal `Response.Content` is the final-answer contract. Historical benchmark reports remain unchanged and readable.

**Release admission:** Stop old workers and inventory *all* nonterminal Agent Runs in the actual PostgreSQL/SQLite Kernel Store before cutover. Drain or explicitly quarantine affected work and reconcile old Host transcripts separately; lost phases cannot be inferred from normalized text. Read-only queries and the required operator sequence appear in the [phase upgrade note](releases/unreleased-openai-response-phases.md). Do not automatically migrate, rehash or replay effects. Streaming encrypted reasoning is retained from an exact-matching completed `response.output_item.done` item when the terminal response omits it; no partial or invented ciphertext is allowed.

**Reference:** [OpenAI response phase upgrade note](releases/unreleased-openai-response-phases.md). Publish only in a new immutable prerelease.

## 2026-10-24 — MCP/A2A redirects fail closed

**Breaking behavior:** MCP and A2A clients reject all HTTP redirects, including same-origin redirects, regardless of whether the host HTTP client's `CheckRedirect` allows them. The adapters previously reattached endpoint-scoped authentication after a redirect without validating the new endpoint. A host rejection still takes precedence; the supplied HTTP client is copied and remains unchanged.

**Host upgrade:** Configure the final MCP endpoint and A2A discovery/interface URLs directly. Trailing-slash normalization, HTTP-to-HTTPS redirects, and cross-origin gateways must be resolved in trusted host configuration before making a protocol call. There is no opt-out or compatibility redirect path. Hosts continue to own DNS/IP policy, TLS, proxy and egress controls.

**API and persistence:** No exported symbols, Kernel states, database schemas, or persisted records change. Existing in-flight work can fail if its frozen endpoint depends on a redirect; reconcile or restart it with an explicitly authorized final binding instead of silently retargeting that work.

**Reference:** [Protocol redirect safety upgrade note](releases/unreleased-protocol-redirect-safety.md). Publish only in a new immutable prerelease.

## 2026-10-23 — ModelInvocation retry/claim boundary (ADR 0011)

**Breaking:** A directly resumed Agent Run no longer bypasses the Model retry due time when `RunExecution` is unset. Every retryable Model failure commits a Feature-owned `RetryAfter`; any premature `Resume` returns `ErrModelInvocationBusy` without reissuing a Provider call. The native Store-fenced and direct Agent paths now have the **same** retry admission contract. There is no immediate-retry compatibility branch.

**Removed API:** `harness.BudgetMiddleware.ModelWithPrepare` has been deleted; it was a second post-intent model input preparation route. Compose all message/Tool schema projections in `agent.Dependencies.PrepareModelRequest`, then run the standard shared-budget `ModelMiddleware`. The old method has no alias or bridge. Pre-intent failures do not create a Shared Budget reservation.

**Persisted state:** Released Pending `ModelInvocation` records with `ExecutionAttempt > 0`, no active claim and no persisted `RetryAfter` are **invalid**. Earlier Beta Runs in that condition must be drained or explicitly reconciled before upgrading; no silent ReadyAt reconstruction, retry replay or state migration is provided. First-attempt, unclaimed pending invocations remain valid.

**Execution safety:** The final `model.Client` boundary reloads the committed claim **after ModelMiddleware and concurrency waiting**, fencing stale Revision/attempt/lease combinations before network dispatch. A stolen or expired Claim leaves a recoverable Pending Run; a permanently invalid post-intent Middleware request instead fails the Run with `agent.model_dispatch_invalid` rather than retrying indefinitely. This costs one extra Store read per physical Model delivery but adds no Kernel state or database schema. It reduces stale-worker duplicate dispatch; it does **not** prove physical exactly-once after upstream delivery.

**Reference:** [ADR 0011 — ModelInvocation Physical Dispatch Claim and Retry Eligibility](adr/0011-model-invocation-lease-and-retry-governance.md).

## 2026-10-23 — Durable Model dispatch / pre-intent preparation

**Breaking:** Agent no longer allows post-intent Model Middleware to rewrite model-visible messages or Tool schemas, including text-only Runs. A single pre-intent Model Request Preparer freezes the Provider/model identity, transcript, output contract, Tool schema and authorized Catalog evidence into `ModelInvocation`. Budget middleware may only apply bounded dispatch restrictions.

**Deleted entrypoints:** `harness.NewContextWindowMiddleware`, `harness.NewRoleModelMiddleware`, `harness.NewCapabilityInvocationModelMiddleware`. No aliases or compatibility middleware are retained. Use `PrepareModelRequest = harness.MaterializeContextWindowRequest` or `harness.NewManagedContextPreparer`, `harness.NewRoleModelRequestPreparer`, and `harness.NewCapabilityInvocationRequestPreparer`. Combine the required stages with `agent.ChainModelRequestPreparers`.

**Persisted state:** `ModelInvocation.RequestHash` now includes ordered original Catalog fingerprints as well as the model-visible Request. Old in-flight Model Invocations are **not supported** by the new runtime and must be drained, cancelled/quarantined or reconciled before deployment; they are not automatically migrated, rehashed or replayed. Kernel and SQL storage schema versions are unchanged.

**Removed behavior:** Role post-intent child instruction fallback, Context double-injection compatibility path, and post-intent shared-budget system guidance. Host middleware that changes the frozen Request now fails before Provider dispatch.

**Reference:** [ADR 0010 — Pre-stable Model Invocation and Request Preparation Contract](adr/0010-prestable-model-dispatch-contract.md). Run release/consumer gates before publishing the next Beta tag.

## 2026-11-15 — PR #113 Handoff single-dispatch and authenticated A2A shadow hard cut

- **Delegation replay admission:** the ordinary `Delegate` / Tool entry and autonomous budget-Waiting recovery now share the *first* immutable `ItemStarted` Store CAS. A duplicate request cannot re-enter a physical Handoff (including after a settled Start receipt); it returns `ErrExecutionOutcomeUnknown` for read-only reconciliation instead. The previous implicit second `StartOrLoad` was an unsafe replay for custom side-effectful ChildRunners.
- **A2A Shadow provenance (breaking API requirement):** all `a2a.NewPlugin` hosts must provide `PluginDependencies.AttestationKey`, and direct `a2a.NewShadowRunner` hosts must provide `ShadowDependencies.AttestationKey` (at least **32 random bytes**). Preserve this Host-private key across process restarts and keep it outside shared Kernel/Turn storage. The adapter HMAC-seals each accepted A2A state/terminal/result transition and validates it even on terminal `LoadRun` shortcuts. Existing unsigned Shadow Runs and runs under an unavailable/rotated key are outcome-unknown, **not** completed/failed/no-effect. No automatic re-signing, implicit migration, or compatibility bypass is supported. See [PR #113 attestation audit and regression matrix](audits/2026-11-15-pr113-single-dispatch-shadow-attestation.md).


### 2026-11-15 — PR #113 second audit: initial A2A uncertainty and public control verification

- An initial `SendMessage` transport error or an unrecognized/malformed first response is **outcome unknown**, not a remote terminal failure. Preserve the HMAC-sealed initial Running shadow and original Message ID, never issue a second SendMessage, never mint a terminal failure/cancellation proof, and return `ErrRemoteOutcomeUnknown`. If the first ACK did not include a trustworthy remote Task ID, GET and automatic retry are unavailable; the original effect requires explicit operator/remote-provider reconciliation.
- Previously observed terminal snapshots cannot bypass proof verification through `Plugin.Cancel`; input Resume also verifies before acting. An old unsigned shadow or unavailable/rotated Host key fails closed instead of returning a false terminal/no-effect receipt. Host compositions must supply the same deployment-stable, purpose-isolated secret on all processes and across restarts.

### 2026-11-15 — PR #113 final audit: resumed A2A input single-dispatch

- **Behavioral hard cut:** if an A2A `ResumeRun` input was physically dispatched but its response is missing, invalid or cannot be durably committed, its signed pending input intent remains unresolved. `ResumeRun` no longer sends the same `MessageID` again; `LoadRun` can read a later verified terminal original Task, but a nonterminal `GetTask` is not evidence of remote no-effect. The original task may still be cancelled with authenticated control. Operators must explicitly reconcile outcomes that never become terminal; stable Message IDs do **not** imply remote at-most-once processing.
- **Error disclosure:** resumed input transport errors now surface only `ErrRemoteOutcomeUnknown` without directly returning untrusted provider text. This also changes the deterministic A2A evaluation corpus (dataset revision 2) from resend-based completion to single-dispatch/read-only reconciliation.

### 2026-11-15 — PR #113 A2A Control Admission hard cut (final independent P1 review)

- **No late physical effects after cancellation ACK:** A2A `ResumeRun` and `CancelRun` now serialize their *external* operation admission through the original signed Kernel revision CAS and preserve an exclusive pending physical intent until the original callback actually returns. `LoadRun` and subsequent Controls return `ErrRemoteOutcomeUnknown` rather than certifying remote terminal status while a submitted Send/Cancel may still begin. A pending, returned cancellation response is not permission to resend `CancelTask`; the original remote task may be reconciled via read-only GET once the physical return marker has been durably recorded.
- **Caller Revision remains authoritative:** `Plugin.ResumeRun`/`Plugin.Cancel` no longer rebind stale `expectedRevision` requests to a newer remote input wait after Host routing. A changed revision fails with `kernel.ErrConflict` before external calls. Remote GetTask transport errors are returned as stable non-sensitive unknown-outcome errors, not untrusted provider text.
- **Unresolved after crash:** previously admitted sends/cancels without a durable original callback-return fact remain blocked for explicit operator/remote-provider reconciliation. No timeout-based re-admission, response-ID de-duplication assumption, legacy proof compatibility, or synthetic no-effect ACK is introduced. The A2A evaluation corpus is now revision 3.


### AC-07 continuation and relation hard cut

- The continuation queue and Job schema are v2; use the exported
  `continuation.QueueName`, `JobKind`, and `SchemaVersion`. No v1 job
  compatibility decoder or dual dispatch path. Existing deployments must
  stop old consumers and reconcile original in-flight Runtime facts before
  switching to a new queue profile.
- `NewScheduler` consumes committed Wakeup metadata directly; remove
  `TriggerRegistration`, `RegisterTriggers`, `continuationadapter.Triggers`
  and the redundant `continuationadapter.Resumers` wrapper; register the same
  Runner directly with `RegisterResumer(agent.RunKind, runner)`. Use `TriggerRunReady`, `TriggerToolWait`
  (exact wait generation), or `TriggerChildTerminal` (original relation).
- Reconciliation requires bounded paging. Remove `ListAll`,
  `ListReconcileCandidates`, `MarkObserved`, and `ReconcileGuard`; use
  `GetByChild`, `ListChildren`, `ListReconcilePage`, and the delivery-only
  `MarkEnqueued` watermark.
- Workers no longer serialize Run IDs in a process-local lock. All actual
  resumers must enforce original Runtime execution ownership and CAS; Queue
  leases remain delivery leases.

### AC-08 Context authority and archive hard cut

- Removed `Manager.Capture`, `CaptureRequest`, `Manager.BindModelWindow`,
  `Manager.CompactToolResults` and `ToolCompactionResult`. Agent sampling
  retains its original Runtime history; Host transcript evolution uses
  `Open`, and pressure candidates use `CompactToolPressure` /
  `CompactPortable` followed by `Rollover` when committed. A rollover seals
  only a valid, complete Tool transcript.
- All structured Context artifacts use the lossless JSON encoding, including
  values representable as float64. Unmarked structured artifacts are rejected.
  Text-only artifacts retain their encoding. Pressure markers use fixed-width
  byte counts to avoid recursively archiving already-compacted markers.
- This is a fresh-profile cut. Resolve original in-flight obligations with
  the old writer and retain/export the old profile before switching; do not
  reinterpret old archive IDs or mix writers.
