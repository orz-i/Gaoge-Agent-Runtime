# Deployment boundary

Gaoge Agent Runtime is an SDK and set of composable adapters, not a standalone
server distribution. The repository therefore does not publish a canonical
application Docker image: there is no single executable, provider credential
model, worker topology, or migration lifecycle that would be correct for every
host.

A production host is responsible for composing and deploying:

- the HTTP adapter and whichever feature modules it exposes;
- model/tool/provider implementations and outbound network policy;
- PostgreSQL migrations and connection lifecycle when durable SQL storage is
  used;
- Redis queue/feed clients and continuation workers when those capabilities are
  enabled; built-in Redis Claim now reclaims abandoned leases without a separate
  Reaper, and the Worker renews active leases. Custom queue adapters lacking
  `Renew` must keep handler execution shorter than the lease visibility timeout;
  monitor dead letters and lease-recovery errors;
- OpenTelemetry SDK/exporter/Collector configuration;
- process shutdown, health/readiness, secrets, autoscaling, and rollout policy;
- deployment-owned Agent/Harness execution policy. Agent constructor limits and
  `harness.Dependencies.Execution` are hard ceilings for new executions;
  per-Run, frozen Role, or Turn-level values may tighten but not widen them.

The Runtime defaults are intentionally safe without requiring product resources
to carry execution budgets. Agent defaults bound model/Tool loops; a
Harness composed with shared Budget middleware defaults to 32 descendant Runs,
8 active execution slots, and delegation depth 4 while leaving shared
model/Tool/token ceilings unset. Hosts may replace those deployment defaults at
composition time. Do not expose the low-level limits as a generic user/Admin
settings panel unless a separate product policy owns and enforces that surface.

The repository's `docker-compose.test.yml` is test infrastructure only. It
starts PostgreSQL and Redis for real-engine verification and is not a production
deployment manifest.

## MCP and A2A outbound endpoints

Configure the final protocol URLs directly. MCP and A2A clients reject every
HTTP redirect, including same-origin trailing-slash or HTTP-to-HTTPS redirects.
Endpoint-scoped authentication stays bound to the validated endpoint; no
redirect destination is contacted. A host `CheckRedirect` rejection is retained,
but a host allow decision cannot override the adapter's refusal. The host's
HTTP client is copied rather than modified.

Hosts still own endpoint authorization, DNS/IP validation, TLS, proxies and
network egress. Resolve any endpoint change through that policy before creating
new work; do not silently replace a frozen A2A binding or replay uncertain Tool
effects against a different target. See the
[protocol redirect upgrade note](releases/archive/unreleased-protocol-redirect-safety.md).

## Containerized hosts

Containerized applications should build the **host executable** in the host
repository, not wrap this SDK in a generic image. Pin every Agent Runtime Go
module to the same release cohort, run migrations from a host-controlled
migration job, and keep old/new workers from processing the same durable work
unless that mixed-version topology has explicit compatibility evidence.

### Harness root Invocation migration

Before starting upgraded Harness workers, run `harnesspostgres.Migrate(db)` to
add `uk_harness_invocation_root`, a partial unique index on
`agent_harness_invocations.turn_id` where `parent_item_id = ''`. Each Turn has
one root Invocation across Agent and command capabilities; changing RequestID
cannot create another root. `RetryInvocation` retains that root identity and
rotates its execution attempt as before. Custom Harness Stores must enforce
the same atomic `CreateInvocation` constraint.

If historical data contains multiple roots for a Turn, or a nonempty
`parent_item_id` consisting entirely of whitespace under Go `strings.TrimSpace`
(including tabs and Unicode whitespace such as nonbreaking spaces), migration
fails without deleting or normalizing those records. The host must review
their Run outcomes and external effects, reconcile the affected Turns
explicitly, then rerun migration. Do not silently select, rewrite or delete a
root to make the index succeed. Keep old workers stopped during this migration
and rollout.

### Continuation delivery profile v2

AC-07 uses a fresh `runtime-continuations-v2` queue and
`runtime.continuation.v2` payloads. Stop old workers before switching profiles;
do not reinterpret or delete old in-flight deliveries. The Host must explicitly
reconcile any old outstanding operations using their original Runtime facts.
No production migration is performed by this release.

The scheduler projects committed Wakeup metadata directly. It coalesces events
at the same Run revision and wait generation, and uses the original due time.
The bounded relation pager is required for reconciliation; adapters scan at
most 128 indexed child IDs per tick. A single monotonic delivery watermark
advances after durable queue acceptance. Failed candidates are revisited after
cursor wrap, without an independent in-process retry backlog. Parent/child
ownership remains immutable. For production use `RequireDurableQueue` and
configure Redis persistence and retention. Queue leases and ACKs govern
delivery only, not native execution admission or external effect settlement.

For telemetry, inject the host's OpenTelemetry provider into
`go/agent-runtime-otel` and export to an OTLP endpoint/Collector. For state and
recovery requirements, follow the
[integration contract](integration-contract.md) and
[reliability evidence map](reliability.md).
