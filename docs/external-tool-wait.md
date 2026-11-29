# Durable external Tool waits

Introduced in 0.1.0-beta.20. The PR #164 Agent-centric contract uses the coordinated beta.24 cohort and Agent-aware HTTP projection. See [breaking changes](breaking-changes.md#pr-164-agent-centric-runtime).

An executor may return an ExecutionResult with a pending receipt and PendingExecution. Omitted Pending and scheduled preserve the existing delayed retry behavior. external_result suspends the call until a trusted host reports that its durable receipt is available. child_terminal suspends the parent until its owned child reaches a terminal state.

## Host sequence

1. Create or load one idempotent operation keyed by Run and call identity. Compute the canonical input digest in the host.
2. Return Content containing valid JSON, a Receipt with pending disposition, and PendingExecution with external_result, stable operationID, inputDigest and deadlineAt.
3. Wait for the Agent's durable registration. QueryPendingTool(runID, callID) returns the current identity, wait generation and frozen deadline. Do not make the operation claimable before that registration.
4. Persist the operation receipt and a retryable host notification outbox.
5. Call NotifyExternalToolResultReady with runID, callID, operationID, inputDigest and stable signalID.
6. The SDK commits readiness and a Wakeup outbox fact in the same CAS. On resumption the executor reads the saved receipt; it must return a completed result rather than submit another pending descriptor.

The notification carries no result payload, grants no authorization and cannot extend a deadline. Hosts authorize the Actor/Run before using these in-process ports. No HTTP notification write endpoint is provided.

Identical signals are idempotent, including after consumption. Conflicting identity or signal is rejected. A cancelled/expired call cannot be revived. Keep the host receipt outbox until the SDK acknowledges notification; retry transient errors using the same signal.

A provider may emit a readiness notification **inside `Tool.Execute`**, before the Agent has committed `ToolWait`. Persist the exact notification in a **host-owned durable source before attempting delivery**. `agent.ErrToolSignalNotReady` is a negative acknowledgment: the SDK has not stored that notification or its Wakeup. Keep the host record and retry the identical Run/Call/operation/digest/SignalID after the wait is committed. If the SDK commits readiness but the host crashes before acknowledging its own source, replay the same notification; only then may the host remove its record. This is a host responsibility, not a Kernel inbox. Even after readiness is committed, unresolved Provider results must remain retryable; the Continuation Worker NACKs until the injected trusted `ToolOutcomeVerifier` independently confirms an actual COMMIT.

## Recovery and execution trees

Wait generations are independent of Run revisions. Deadline and readiness deliveries validate their wait generation and use the current CAS. If an unrelated revision lands between the continuation's load and its generation-guarded resume, the dispatcher retries against the latest Run within a bounded budget. Continued CAS contention returns a retryable error to the leased Worker for NACK/redelivery; it must never be interpreted as a completed wakeup. Obsolete generations and terminal Runs are no-ops. The deadline is projected once from durable registration; normal waiting does not call the executor/model or requeue once per second.

Use the SDK transition outbox, continuation dispatcher and first-party Agent resumer. ResumeToolWait supplies generation validation. If a host wraps the Agent resumer, its wrapper must preserve the ToolWaitResumer contract. Child-terminal deliveries resolve the current parent revision; relation reconciliation can reproject a child fact consumed before its parent committed waiting.

Harness local Agent delegation uses child-terminal waits. Remote delegation retains its own protocol observation and original terminal evidence; the local Runtime does not infer a remote result.

Run lifecycle remains running during external/child waiting. PendingToolView / HTTP pendingTool expose only kind, callID, toolKey, deadline and readiness. Internal operation correlation, digest, signal cache and opaque waiting representation are not public HTTP fields.

The HTTP adapter is Agent-aware: authorized Run reads and cancellation, and
the Agent start endpoint, use `runtimehttp.SnapshotResponse`. For Agent Runs
it reads the bounded public `agent.ViewState` and projects `pendingTool`.
No separate pending-tool projector registration is required. Hosts use the
typed SDK query/view rather than parsing private `Run.State`.

## Verification and adoption

The implementation is covered by Agent, Continuation, Harness, HTTP, PostgreSQL-adapter and Redis-queue fixtures, including deterministic 60-second waits, duplicate signals, cancellation/deadline, revision changes, commit crashes and parent/child recovery.

Real service tests require TEST_POSTGRES_DSN (a PostgreSQL URL) / TEST_REDIS_ADDR; an absent variable skips those tests. The current real-engine fixtures include `TestRealPostgresExternalWaitRecoveryAndOutboxGeneration`, `TestRealPostgresNativeExternalSignalAndVerifiedReceipt` and `TestRealRedisContinuationWaitGenerationSurvivesQueueReconstruction`; the Agent fixtures cover early signals, duplicate delivery and lost acknowledgement. These verify the SDK and test-owned receipt sources, not the durability of a particular production Host notification source or external Provider. Adapter fixture success alone does not establish a live service pass. Keep module tags, the GitHub TypeScript archive and the consumer pin in the same release cohort. After persisting typed waits, use a forward upgrade rather than resuming that state with an older SDK.
