# Optional automatic WorkingState

Automatic WorkingState is opt-in Context maintenance in the original Agent Run.
It generates a bounded semantic summary before the first business model call
when historical Context is under pressure. Original transcript evidence remains
in the existing exact Artifacts. The summary is task data, never Tool authority.

The implementation follows the [Stage 4 design](plans/working-state-auto-summary-stage4.md).
It does not invoke a Provider inside a transcript source, request preparer or
token counter, and introduces no Kernel RunKind, Store method or SQL column.

## Configuration

Set a frozen summary policy alongside the original per-call output ceiling in
[OpenAgentSession](agent-session.md), with `Context.ReadArtifacts: true`:

```go
session, err := harness.OpenAgentSession(harness.AgentSessionOptions{
    Runtime: runtime, Store: harnessStore, Model: modelClient,
    Session: harness.SessionOptions{Config: harness.ConfigSnapshot{
        AgentSpec: harness.AgentSpec{
            Model: selectedModel,
            MaxModelOutputTokens: 1024,
        },
        WorkingStateSummary: &agent.WorkingStateSummaryPolicy{
            MaxInputTokens: 8192,
            MaxSerializedBytes: 64 << 10,
        },
        // Configure the original ContextPolicy here.
    }},
    // Pair business Tools and policies in LocalTools when required.
    Context: harness.AgentSessionContextOptions{
        ResolveWindow: resolveWindow,
        ReadArtifacts: true,
    },
})
```

The numeric input limits are examples of additional service bounds, not model
capacities. The Host must still resolve the actual routed model window and
reserve at least the original output ceiling. A nil policy leaves automatic
summary disabled, with the original request and hash semantics. Registering a
Tool or including an evidence reference does not select or authorize that Tool.

Reopen the original Session with the same Summary, Context and budget
bindings. A budgeted Summary shares the physical admission, receipt and usage
settlement used for business sampling. When it cannot be admitted or would
consume the last available shared Model call, the Agent skips it. The live
Store transaction checks the final candidate before dispatch.

The window resolver and token counter are read-only measurement dependencies.
The Agent commits the original input binding and cursor before preparing an
eligible new Model request. Input arriving during a frozen Summary can enter
the later business request.

## Trigger and state ownership

Each Turn can create at most one logical summary invocation, before its first
business sampling. Explicit `RetryInvocation` starts a new Run for the same Turn
and skips summary; it cannot purchase a second summary or add a missed one.
The Context must be owned by that root Run, source-aligned,
and contain safely removable history. Eager Tool/runtime tails, read-only or
Handoff contexts, unsupported replay/media, insufficient input/call allowance,
and unrepresentable WorkingState provenance do not create a summary call.
The current v3 recipe requires a lossless source Checkpoint and preserves JSON number
literals in its [archives](releases/archive/unreleased-context-archive-fidelity.md).
The same recipe and Checkpoint encoding are used when recovery reconstructs
an already admitted summary.

Summary supports only portable `temperature`, `top_p` and `reasoning.effort`
ModelOptions. Other Provider-native options may carry Tools, continuation or
Context mutations, so their presence skips summary and preserves the original
business options. Exact summary input counting uses its real, deterministically
derived invocation ID. Prospective business candidates include the full ID
envelope in their counter-free byte upper bound. Raw JSON number spelling is
retained whenever canonicalization would undercount the typed request.

A Host-supplied WorkingState takes priority. A carried Host or unknown-origin
state is also preserved. Automatic replacement requires a verified prior
automatic state from the same Session and compatible policy. The Runtime checks
the original root/Run/receipt and reconstructs that state; it does not trust a
kind string or a model-generated ID as proof.

The model returns only goal, constraints, completed work, pending work and
decisions. Runtime supplies Source, the next branch-local Version, authorized
EvidenceRefs and `Derivation` identifying the original summary Run/invocation,
request hash and policy version. Derivation is included in the Window hash and
the existing 16 KiB state limit. Explicit Host updates cannot forge this field;
a later manual replacement without it stops automatic overwrites.

## Costs and failure behavior

A successful summary normally adds one logical model call before the business
calls. It uses the original Run's frozen per-call cap and charges actual usage
to the original cumulative limits and allowance. Summary input is independently
measured, including its schema and instructions; an oversized request is never
sent merely because it is called a summary. No additional allowance is granted.

Known invalid/refused summary output is consumed and charged once without
installing state or executing Tools, then the original lossless Context path
can continue if budget permits. The Runtime does not run a formatting-repair
loop. An unknown physical outcome remains unknown; it cannot trigger a retry
or a business fallback without the original no-effect/recovery authority.

Compare complete cost: summary, business and any setup/warmup calls, actual
usage coverage, physical attempts and request bytes. A smaller business prompt
alone does not prove lower total cost or better task quality.

## Freeze, recovery and compatibility

The summary purpose and complete source/recipe are part of the durable model
intent hash. Recovery keeps its original Provider binding, request, cap and
source. A completed receipt is applied in this order:

`completed summary → exact Artifact/Context commit → consumed receipt + usage → business intent`

A lost Context commit acknowledgement is reconciled only against the exact
target rebuilt from the original receipt. A changed active head remains a
detached branch. Legitimate Accepted-to-Running projection changes are checked
explicitly; unrelated checkpoint changes, cancellation or foreign ownership
are not a reason to pick a new source or retry CAS blindly.
The frozen commit time is at least the source Turn's stored time; recovery
reconstructs that same floor after an applied commit with a lost acknowledgement.

The summary is never a business final answer, never enters the ordinary
assistant transcript, never completes RequiredToolKeys and never supplies
business Provider continuation/replay state. A frozen business intent resumes
without another summary or another request projection.

Runtime loads the original Summary Effect and sealed request. A recorded
outcome can complete Summary installation after a restart. An unknown outcome
retains its original admission and usage until trusted reconciliation.
Reopening uses the original Context and ledger scope.

Use the current storage profile described in [breaking changes](breaking-changes.md).
The real process acceptance is in
[working-state recovery tests](../integration/continuation-e2e/auto_working_state_recovery_real_test.go).

See the [Stage 4 acceptance record](audits/2026-11-20-automatic-working-state-stage4.md)
for the actual fault matrix, reader proof and paired fixture measurements.
The [independent Stage 4 review](audits/2026-11-20-automatic-working-state-stage4-review.md)
records the subsequent input-bound, missing-Run and commit-time fixes.
