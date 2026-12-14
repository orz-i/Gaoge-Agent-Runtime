# Reliability guarantees and evidence

Recovery preserves the Run and original Effect identities. A committed
admission fences an external send until Runtime has the original outcome or
trusted evidence that the operation never happened. The computation lease can
expire independently of that evidence. The same Store contract applies to
Memory, SQLite and PostgreSQL. See [ADR 0020](adr/0020-agent-centric-runtime-hard-cut.md).

## Failure boundaries

| Boundary | Required recovery behavior | Executable evidence |
| --- | --- | --- |
| Admission failed before commit | No Effect, external send or reserved usage from that attempt. | `RunNativeEffectSuite/commit-boundaries/admit-before`, `RunEffectAdmissionCommitRollback` |
| Admission committed, acknowledgement lost | Keep the pending operation and refuse a fresh send or inferred cancellation. | `RunNativeEffectSuite/commit-boundaries/admit-ack-lost` |
| Provider or Tool result unavailable | Wait for the exact original verified result and keep any shared usage reservation. | `TestRealPostgresNativeEffectAcrossProcessExit` pending cases |
| Original result committed before consumption | Consume it once and repair Host projection after restart. | `TestRealPostgresNativeEffectAcrossProcessExit` recorded cases |
| Cancellation competes with a pending Model or child | Keep the pending Effect. A proved undispatched child can cancel in the native subtree transaction. | `RunNativeEffectSuite/cancellation-and-children`, `RunNativeEffectSuite/child-origin` |
| Journal or outbox INSERT fails | Roll back the Run, journal and wakeup together. | `TestRealPostgresRunJournalOutboxRollbackTogether` |
| Queue worker disappears before ACK | Reclaim expired delivery and reject stale worker operations. | `TestRedisQueueClaimRecoversAbandonedLease`, `TestRealRedisExpiredLeaseRecoveryFencesStaleWorker` |
| Child finishes before the original parent wait commits | Reconcile the known result when a later parent revision opens the wait. | `TestRealPostgresSchedulerReconcileSurvivesRestartAndLateParentWait` |

The process tests exit after an actual PostgreSQL commit before Go defers can
run. The parent uses a new Runtime and tracks Model and Tool entries
independently. The unknown cases retain exactly one original send. The recorded
cases verify completion and accounting from that same receipt.

### Continuation queue lease recovery

The Redis `Claim` transaction sweeps **at most 128 expired leases** before selecting
ready work. Repeated claims drain larger expiry backlogs, applying the existing
retry backoff or dead-letter limit and fencing the old lease generation. A
replacement worker therefore needs neither a separate Reaper nor a call from the
crashed worker. Explicit `Reap` remains available for operational recovery.

The continuation Worker claims one job at a time (up to `ClaimLimit` per poll)
rather than leasing a batch before serial dispatch. While dispatch is active,
it renews the lease through the optional `Renew` queue capability, at an
interval of `min(visibilityTimeout/3, 30s)` (with a 1ms lower bound). Both built-in
Memory and Redis queues implement `Renew`. On renewal failure the Worker cancels
the dispatch context, reports the lease error, and avoids treating the lost
lease as a successful acknowledgement. A handler must honor context cancellation;
this does not turn an external side effect into exactly-once execution.

The `DeliveryQueue` interface remains compatible with host-defined queues that
do not implement `Renew`. For such queues, the host must ensure dispatch finishes
within the configured visibility timeout, or provide an equivalent lease
extension mechanism. Redis ready-queue priority selection and historical Job
retention are **not** bounded by this change; large backlogs and retention
policy remain separate scaling work.

### Bounded child-terminal reconciliation

The scheduler requires `runrelation.ReconciliationPager`. Memory, SQLite and
PostgreSQL scan at most 128 indexed ChildRunIDs per tick. SQL joins the scanned
IDs to current Run statuses; the same scheduler predicate handles outbox
projection and recovery. `MarkEnqueued` advances monotonic delivery progress
only after durable queue acceptance. A later parent revision reopens the
relation to repair early-child/late-parent waits. The cursor is disposable;
failed rows remain unmarked and are retried after the next wrap. There is no
full-table fallback or independent in-process retry queue.

AC-07's v2 continuation profile uses one ordinary wakeup and one
generation-bound Tool wait wakeup, plus the original child-terminal relation
fact. A Worker invokes the same Runtime resumer as an embedded caller;
concurrent delivery and direct calls compete on native execution admission.
A queue ACK, progress watermark, or telemetry event grants no execution or
effect settlement. Production hosts must configure a durable Redis queue.
The existing protected terminal-delivery fence still requires trusted Runtime
quarantine evidence; delivery exhaustion cannot itself close an unknown Run.

Sources: [PostgreSQL agent recovery](../integration/continuation-e2e/native_effect_process_real_test.go),
[PostgreSQL atomicity](../go/agent-runtime-postgres/atomicity_real_test.go),
[Redis lease recovery](../go/agent-runtime-redis/recovery_real_test.go).

### Single-Agent Session task recovery

The PostgreSQL process test exits with a pending or recorded model or Tool
Effect. A fresh Session reopens the same Run and Turn. Recorded outcomes resume
with the original usage and an idempotent terminal projection. Pending outcomes
keep their original dispatch and usage reservation until reconciliation. An
append-only fixture records every provider or Tool entry to detect repeats.
[Native Effect process matrix](../integration/continuation-e2e/native_effect_process_real_test.go)

The working-state summary process tests verify original invocation identity and
request hash, archived task facts, exact usage, and terminal Resume idempotency
after summary and Context commit interruptions. The invoice fixture uses a
scripted model and validates the final amount from the archived evidence.
[Working-state recovery tests](../integration/continuation-e2e/auto_working_state_recovery_real_test.go)

## Runtime-owned execution policy

Execution safety is owned by Runtime composition rather than product member configuration or
Environment resources. Agent constructor limits are deployment hard ceilings;
per-Run and frozen member limits can only tighten them. The zero-config direct
Agent defaults remain 8 model calls and 16 local Tool calls.

Harness resolves a deployment-owned execution policy for every new Turn. When a
shared budget is composed, the zero-config shared ledger uses broad topology
fuses of 32 descendant Runs and 8 concurrently active execution slots. Shared
model/Tool/token ceilings remain unset by default, so the ledger observes those
dimensions without recreating a product-facing fixed budget. New Turns also
freeze a delegation depth of 4 unless the deployment or Turn requests a smaller
bound. Existing persisted Turns are loaded as stored and are never rewritten to
new defaults during recovery.

Subordinate limits cannot widen deployment policy. Budget admission failures
carry a structured denied dimension; Agent terminal errors preserve dimensions
such as `agent.shared_llm_calls_budget`. Exhausting the child-Run ceiling through
the delegation Tool instead becomes a recoverable model-visible Tool error and
removes further delegation from the current Agent Run, allowing the model to
finish from already collected information without bypassing the hard guard.

Hosts inject Harness policy through `harness.Dependencies.Execution`; it is a
composition/deployment concern, not a global Admin control plane. See
[ADR 0002](adr/0002-runtime-owned-execution-policy-v1.md).

## External call execution policy

`agent.ExecutionPolicy` bounds model and Tool calls independently with a
per-call timeout, maximum attempts, exponential backoff with deterministic
jitter, and a per-Runner concurrency semaphore. Waiting for a concurrency slot
honors the caller context, so overload creates backpressure instead of an
unbounded goroutine/queue inside the Agent runner. When a Run has `DeadlineAt`,
each model/Tool call is additionally bounded by the remaining Run lifetime.
Model/Tool/selector panics are contained at the external-call boundary and
converted to structural Runtime errors rather than crashing the process.

A permitted Model retry keeps the original logical invocation and frozen
request. Runtime retries only after known no-send or retryable no-effect
evidence. A timeout or ambiguous error after admission keeps the pending
Effect. Lease expiry alone cannot trigger another provider call.

Tool retries are deliberately stricter. The default maximum is two attempts, but
the second attempt occurs only when an executor returns
a valid `tools.RetryableNoEffectResult` for the exact original call ID. A Tool timeout is ambiguous with respect to an
external side effect and is therefore not retried automatically. Hosts should
prefer downstream idempotency keys or reconciliation before opting a Tool into
retries. Provider-hosted Tool resolution is read-only, so its timeout is safely
retried within the same bounded Tool policy.

Timeout enforcement is cooperative: model clients, Tool executors, hosted-Tool
resolvers and selectors must honor `context.Context` cancellation/deadlines.
Runtime intentionally does not detach an uncooperative call into an orphaned
goroutine merely to return early, because that would leak work and could allow
unknown side effects to continue after the Run moved on.

Unit evidence is in `agent/execution_policy_test.go`; real-provider rate limits,
provider-side idempotency and distributed fairness remain host/adapter concerns.

## Existing complementary coverage

| Guarantee | Tests and evidence level |
| --- | --- |
| Outbox projection recovers a committed wakeup; enqueue-before-ack replay creates one logical job | `TestProjectorRecoversCommittedSelfTriggersAfterCrashBeforeEnqueue` and `TestProjectorRetryAfterEnqueueBeforeOutboxAckDoesNotDuplicateJob` in [continuation fault tests](../go/agent-runtime/continuation/fault_test.go); in-memory stores |
| Duplicate continuation does not advance a Run twice | `TestDispatcherConsumesDuplicateLogicalContinuationOnce` in the same suite; in-memory stores |
| Concurrent resumes obtain one model execution lease | `TestModelInvocationDuplicateExecutionConsumesOneLogicalReceipt` in the [Agent model invocation fault suite](../go/agent-runtime/agent/model_invocation_fault_test.go); in-memory stores |
| Exact Tool receipts, source-bound approval, external input and descendant control | [Native Effect conformance](../go/agent-runtime/conformance/native_effect.go) against Memory, SQLite and PostgreSQL |
| Kernel CAS, outbox contract, and aggregate reconstruction | `TestRealPostgresKernelStoreConformanceAndRestart` in [PostgreSQL integration tests](../go/agent-runtime-postgres/real_postgres_test.go); real PostgreSQL and independent connections |
| Harness Turn CAS, context checkpoint reconstruction, and shared budget settlement | `TestRealPostgresHarnessContextCASAndRestart` in [Harness PostgreSQL tests](../go/agent-runtime-harness-postgres/real_postgres_test.go) and `TestRealPostgresSharedBudgetRaceAndRestart` in [cross-store budget tests](../integration/continuation-e2e/harness_budget_real_test.go) use independent PostgreSQL connections. |
| Reapplying the current migration preserves populated Kernel aggregate/journal/outbox and Harness Context ownership | The same Kernel and Harness restart tests re-run `Migrate` before final reconstruction; current-version reapplication only, not a historical upgrade matrix. See the [integration contract](integration-contract.md). |

## Reproduce

From the SDK root, using the documented Go, Node, Docker, and C-toolchain
prerequisites:

```sh
make go-race
make integration
```

`make integration` provisions isolated PostgreSQL 16 and Redis 8 from `docker-compose.test.yml`, runs all `TestRealPostgres*` and `TestRealRedis*` tests with `-race -count=1 -v`, and removes those containers afterward. `make integration-otel` is a separate heavy gate: it provisions the pinned OpenTelemetry Collector, emits host-owned OTLP traces/metrics through the Runtime adapter, verifies the Collector debug sink observed the structural signal names, and tears it down. Keeping the Collector gate separate prevents telemetry infrastructure availability from hiding database/queue recovery evidence.

For services provisioned separately, set `TEST_POSTGRES_DSN` and
`TEST_REDIS_ADDR`, then run `make integration-test` (or
`node scripts/run-integration.mjs --external-services`). Run `make integration-otel-test` with `TEST_OTEL_HTTP_ENDPOINT` to exercise a separately provisioned Collector. PostgreSQL tests create
and remove a unique schema per fixture; Redis tests use unique key prefixes.
Use dedicated test services, not production instances.

Ordinary `go test` skips real-engine tests when their environment variables are
absent. Such a successful exit establishes compilation and unit-test results,
not integration evidence. The integration entrypoint requires both variables
when external services are selected. `TestAgentRecoveryCrashProcess` is only a
subprocess helper and intentionally skips when invoked directly.

Store local transcripts in ignored `artifacts/` directories or CI artifacts.
Report the candidate revision, command, actual PASS/FAIL/SKIP results, and service
versions when using these tests as release evidence; this document is a coverage
map, not a claim that any particular candidate passed.

## Limits of the evidence

- The HTTP model is a deterministic fixture. No live provider idempotency,
  retrieval, billing, or streaming compatibility is established by these tests.
- Process-exit recovery is exercised with the database still available. Database
  failover, Redis server restart/data loss, disk failure, network partitions, and
  restoration from backups require separate infrastructure drills.
- Outbox projection and duplicate enqueue are tested with in-memory adapters;
  the whole PostgreSQL-to-Redis continuation chain is not yet crash-tested as
  one distributed deployment.
- Agent subprocess fixtures cover the Model and Tools they dispatch. Each external adapter has separate protocol tests.
- These are correctness checks, not throughput, recovery-time, retention, or
  long-running capacity guarantees.
