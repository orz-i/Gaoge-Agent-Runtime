# Agent Runtime Core

`github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime` is the host-neutral Agent Runtime
Core. The module is split into explicit capability packages such as `kernel`,
`agent`, `handoff`, `tools`, `interaction`, `runrelation`, and `continuation`.
The only built-in orchestration is Agent/SubAgent delegation, not a separate
Team/GroupChat/Workflow engine. There is no compatibility facade or automatic
Runtime-kind selector.

For an in-process durable-contract implementation, use `memory`:

```go
store := memory.NewStore()
runtime, err := kernel.New(kernel.Dependencies{Store: store})
```

Production hosts normally pair Core with the PostgreSQL Store and either the
Redis or memory generation stream adapter.

**Agent state wire hard cut:** original state evidence v3 removes the duplicate
`ModelInvocation.Usage` field (use `Response.Usage`) and omits empty consumed
requests. The original response and transcript are retained. Existing v2 state
is not rehashed or resumed by the v3 decoder; drain it using the previous
writer. SQL schema migration does not convert Agent state.

## Native execution

The Agent leases one Run while computing. `agent.Dependencies.RunExecution`
lets a Host supply a stable owner ID and duration. The default Runner assigns
an internal owner. Root and local child Agents use the same loop. Run
revision, immutable parent identity and budget scope constrain admission.

Model, Summary and Tool dispatch commit an original Effect before calling the
external port. The Effect keeps the exact admitted input, its original result
and the pending, recorded or consumed phase. Run state, usage, journal and
wakeups advance in the same Store transaction. Host Session and Turn
projections follow that commit.

A failed admission acknowledgement leaves dispatch uncertain. `Resume`
reads the original operation and a configured read-only
`ModelOutcomeVerifier` or `ToolOutcomeVerifier` can reconcile actual provider
evidence. Lease expiry carries no evidence about the external result. Late
verified results stay recorded and are reported through `ErrModelLateResult`
or `ErrToolLateResult`.

Tool retries require an exact original-Call-ID no-effect receipt from the
Handler. Use `tools.RetryableNoEffectResult` for a verified transient refusal
and `tools.RecoverableNoEffectResult` for a verified model-correctable refusal.
A locally confirmed interruption before executor entry can close the original
Effect and admit a new attempt under the original logical Call and budget
reservation. An unknown result remains pending until its original owner can
supply evidence.

Approvals resolve the original checkpoint. Budget grants change the blocked
allowance under the same Run revision guard. `NotifyExternalToolResultReady`
records readiness for an existing wait and the trusted verifier supplies its
result. A signal received before the wait is committed returns
`ErrToolSignalNotReady` so the Host can redeliver it from its durable source.
Queue delivery and projection use committed facts.

Runtime owns local cancellation. It preserves already recorded outcomes and
blocks terminal transitions while original effects or children remain
unsettled. Agent cancellation can read a terminal child receipt to settle the
parent's Tool wait. Remote cancellation stays with the selected protocol
adapter and its verified receipt.

The native Budget coordinator records Model and Hosted Tool charges,
including the billing evidence of a rejected Model response. Local Tool
results live in the original Effect, with their usage committed alongside
it. The Store guards both source identity and single consumption.

### Experimental Run-level poison fence

`kernel.Runtime.QuarantineExecution` writes a durable, exact Run/Revision/Generation diagnosis to the **existing Run authority** and invalidates the active execution epoch. Memory, SQLite and PostgreSQL now refuse Acquire, pre-dispatch Check and fenced Apply until a trusted host invokes exact `RepairExecutionQuarantine` or the Run settles terminally. An unrelated nonterminal Feature control cannot silently clear the block. An execution-lease-bound Runtime cannot set or repair it. These methods are **trusted-internal control capabilities**, not authenticated public endpoints: the embedding host must verify the active Run owner, poisoned Feature work and any ambiguous Provider outcome *before* using either method. For newly projected Continuation work, Scheduler opts into `queue.Policy.RequireTerminalFence`: Queue `Nack` and automatic lease-expiry recovery keep the Job retryable even after MaxAttempts unless an explicit `AllowDeadLetter` follows a verified authoritative block. The host provides `continuation.WorkerOptions.TerminalQuarantine`, which MUST validate persisted Run/Actor, immutable Work/Generation and uncertain Provider outcome, commit `QuarantineExecution`, and return nil only after durable success. The Worker retains Queue lease renewal throughout that commit, then permits final Redis NACK. When no trusted callback exists or it fails, the Job remains retryable and the Worker reports `ErrTerminalFenceRequired`; malformed orphan deliveries retain diagnostics rather than inventing a Run proof. This is **not** an authenticated operator repair endpoint or proof of physical exactly-once. **Existing Redis Jobs without the new protected Policy remain legacy/unprotected:** coordinate drain/reprojection or explicit recovery on rollout; stable Job fingerprint changes and automatic upgrade is intentionally not claimed. See the [Stage 2 hard-gate audit](../../docs/audits/2026-10-16-stage2-hard-gates-followup.md) and [terminal-DLQ evidence](../../docs/audits/2026-10-16-stage2-terminal-dlq-handoff.md).

### Experimental identified Apply outcome recovery (S2-G6)

For an external host/Feature that must reconcile an ambiguous Run CAS, opt into
`kernel.Runtime.ApplyIdentified(ctx, runID, expectedRevision, operationID, mutation)`
and `VerifyIdentifiedApply`. The caller MUST choose and durably remember its
stable operation ID, exact expected Run revision and identical intended Mutation
*before* attempting the write. The identified Apply appends one reserved
`kernel.apply.evidence` event **in the same transaction** as Run State,
journal and existing Outbox. Verification can return a committed revision even
when unrelated later revisions or a terminal state have replaced the original
snapshot. When no proof exists and the Run remains at that exact revision,
retry **only the original revision-bound CAS**; if the journal is missing or
Run has advanced without a matching proof, fail closed with
`kernel.ErrApplyOutcomeUnknown`. The same operation ID with different content
or revision fails with `kernel.ErrConflict`, and a known duplicate returns
`kernel.ErrApplyAlreadyCommitted`.

This is an **explicit recovery API**, not a replacement for ordinary `Apply`,
not an authenticated Run access facade and not an external Provider effect
receipt. It scans the retained EventJournal in bounded pages on the cold
recovery path; host retention/compaction must preserve this proof. No new Store
port, table or SQLite schema version is introduced. See the
[Stage 2 identified Apply evidence audit](../../docs/audits/2026-10-16-stage2-g6-identified-apply-evidence.md).

### Stage 4 Hosted Continuation: no ACK without authoritative Run proof

An immutable Redis/Memory Continuation Job is **delivery evidence**, not
proof of Run completion. A `continuation.Dispatcher` now NACKs when the
**authoritative** Run Store returns `kernel.ErrNotFound` during its initial
load, CAS-conflict retry, or terminal-result verification. A disappeared
Run cannot be treated as an obsolete/consumed Job. Protected Jobs remain
retryable until the trusted Host verifies and persists the exact current
Run quarantine; persistent orphan failures require Host monitoring and
reconciliation. Do not expose raw Redis Nack/terminal controls to untrusted
callers. The [real PostgreSQL 16 / Redis 8 fault test](../../docs/audits/2026-10-17-stage4-hosted-orphan-delivery.md)
proves NACK, client/Worker reconstruction and later fenced Run completion.
This is **not** a production Hosted authorization, Provider or physical
exactly-once certification.

**Stage 4 revision-bound self-wakeup correction:** a newer nonterminal Run
Revision alone is **not** proof that an older `RunReady`/`ModelReady`/
`SegmentYielded` Job was consumed. Dispatcher now returns `kernel.ErrConflict`
for these unverified old candidates and for an interleaved CAS conflict,
causing the Worker to NACK rather than incorrectly ACK or blindly replay
external Model/Tool effects against a newer phase. Actual terminal Store
state still permits ACK, and stable child/ToolWait-generation routing is
unchanged. Old Jobs can remain retryable until a trusted Feature/Host uses its
existing current-Revision recovery path or proves consumption; persistent
conflicts require diagnostics and bounded Host intervention. See the
[Stage 4 P1 remediation audit](../../docs/audits/2026-10-17-stage4-p1-revision-wakeup-ack-remediation.md).
This fail-closed safety fix does not certify autonomous recovery or production
Hosted readiness.

## Run kinds and subagents

The built-in model/Tool execution loop is `agent.Runner`. It supports delegated
SubAgents through `handoff.Coordinator`, scoped child Runs, the Harness
Delegation Tool, and authoritative `runrelation.KindDelegation` ownership facts.
The Host chooses the role, model, tool policy, and delegation scope before
dispatch; the Kernel remains neutral about product intent.

Removed orchestration kinds and their APIs are intentionally not loadable or
recoverable as first-party executions. See
[ADR 0018](../../docs/adr/0018-subagent-only-orchestration-hardcut.md) for the
pre-stable breaking change.

Kernel terminal output remains feature-neutral through `kernel.Result`; each
Feature owns the schema placed in that result. Provider-specific protocols and
host business objects stay outside Kernel.
