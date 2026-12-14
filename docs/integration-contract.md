# Integration and upgrade contract

This is the supported integration boundary for the current Beta release. It
records executable expectations for hosts and consumers; it does not declare
the SDK API stable under SemVer v1. HTTP `v1` identifies the protocol namespace.
The [support policy](../SUPPORT.md) still allows documented changes between
prereleases and supports only the latest Beta.

## Choose one release

Pin `github.com/orz-i/Gaoge-Agent-Runtime` to one exact prerelease tag and the
TypeScript client to that release's GitHub archive. Runtime, Harness, HTTP,
protocol and persistence packages share this root module without changing
their import paths. Do not combine client, worker and schema versions based
only on their shared HTTP `v1` path. Mixed-release rolling upgrades are not
currently covered by the gate.

Use the root README's tested toolchain for release validation. The TypeScript
package's Node.js >=20 engine declaration is a consumer minimum; the workspace
and release tests use Node.js 24 LTS+. No claim is made that every permitted
Node version has been exercised.

## Go host boundary

| Boundary | Integration requirement |
| --- | --- |
| `kernel.Store` | Commit aggregate replacement, revision CAS, journal append and required transition outbox entries atomically. Keep journal reads bounded and outbox leases fenced. Run the public conformance suite for custom implementations. |
| Model and Tool ports | Inject `model.Client`, `tools.Catalog` and `tools.Executor` explicitly. **P3 breaking Go contract:** `model.Message.Content` is now ordered `[]model.ContentPart`, not a string; use `model.TextParts` and explicit strict `model.PlainText`. A User image/PDF `MediaSource` must be Host-authorized HTTPS URL or Provider-scoped `file_id`; media mutation after Model intent is denied. OpenAI/Anthropic map supported ordered blocks; referenced audio is not supported and fails before network dispatch. With managed Context, an exact Provider-aware TokenCounter is mandatory for media. Old persisted string-Content runs need drain/quarantine before beta.24 cutover; no bridge or dual-content API. Preserve Run/invocation identity, the host's Tool effect idempotency policy and independent ProviderReplay authority. A durable receipt is not exactly-one physical request. |
| Features and workers | Compose declared `Requires`/`Provides` capabilities explicitly. The host owns worker startup, shutdown, delivery and reconciliation; installing a module does not start background recovery. |
| Harness Store | Preserve revision checks, immutable Session configuration and Context, atomic Interaction resolution, direct `GetItem` by globally unique ID and bounded `ListItems`. Clone values across persistence boundaries. Session Items project the original Run and Effect facts. |
| PostgreSQL | Supply `*gorm.DB`. Call `postgres.Migrate` to initialize or verify the current Kernel profile and `harnesspostgres.Migrate` for Harness persistence, then construct the stores. |
| Redis | Supply the client, queue/feed configuration and clock where applicable. Queue delivery is leased and may repeat; semantic feeds have finite retention. |
| HTTP and protocol edges | The host resolves principals and object authorization and supplies provider credentials, outbound HTTP clients and endpoint policy. MCP/A2A protocol support is adapter-specific. |

**P3 token-admission hard cut:** Hosts must call
`context.Manager.AssessModelRequest(ctx, model.Request, window, policy)`
after completing the canonical Model request. The previous public
`AssessRequest(ctx, any, ...)` is deleted: it could estimate an
arbitrary JSON map as text even when it contained remote media.
Decode and validate external JSON/Host envelopes into `model.Request`
before admission; there is no permissive generic overload. Media
requires trusted exact provider-aware counting and fails closed if
that count is unavailable. Text-only fallback is restricted to the
canonical typed request.

The checked external consumers live in [contracts/consumers/go](../contracts/consumers/go).
The 13 Runtime consumers pin constructor signatures across the root module and
explicitly spell out the Kernel Store, Harness Store, model, tool, worker and Run-authorizer
interfaces. Required port methods cannot be added silently behind an embedded
SDK interface. The core consumer also runs a complete Agent with a local model
adapter, and the HTTP consumer mounts and calls the Run route.

## HTTP and TypeScript boundary

The canonical protocol description is
[OpenAPI](../contracts/agent-runtime/v1/openapi.yaml), with capability route
fragments alongside it. The TypeScript client exports through its package root.
Host/provider internals and private persisted feature state are not additional
public client APIs.

| Concern | Consumer behavior |
| --- | --- |
| Starting work | Use the feature-specific start API. Supply a stable `clientRunID` when the caller needs to recover a lost response. Before reissuing an ambiguous start, load that Run and reconcile its state; a repeated POST is not a universal replay-success contract. |
| Revision CAS | Use the authoritative snapshot's `run.revision` for `expectedRevision`. A conflict requires reloading and making a new decision. A feed/journal sequence is not a revision. |
| Snapshot | `run`, opaque `state`, and `eventHead` form the envelope. `checkpoint` and `result` are omitted when absent. Their payload/content values remain feature-owned JSON. |
| Run kind | Treat `kind` as an extensible feature-owned string. Built-ins include `agent` and its `agent.remote` shadow. Generic Run reads may include host extensions. |
| Journal | Page `/runs/{runID}/events` with exclusive `afterSeq` and a bounded `limit`. Persist the last processed journal sequence independently of semantic feed cursors. |
| Feed | Persist the last processed feed sequence, tolerate reconnect replay, and stop on `terminal`. On cursor expiry, restore an authoritative snapshot and use the returned feed head. Run and Harness feeds have separate cursors and recovery headers. Terminal TurnFeed delivery is observational and may be republished after a committed recovery; deduplicate by Turn and terminal status. |
| Hosted Tool Call identity | With a Harness shared budget, a native Provider Tool's terminal status (including `completed` or `failed`) does not by itself certify a distinct charge. Every accounted `model.HostedToolCall` needs the actual stable Provider-owned `ID`. Missing/whitespace-only IDs leave the original dispatched Model reservation and native quota Held with `budget.ErrInvalidUsage`, even in mixed named/anonymous responses; the identical invocation may not be resent. Separate final-only text responses have zero fresh native allowance. Older anonymous settled totals remain incomplete in read-only `ToolUsage` and require explicit Host reconciliation, never synthetic IDs. |
| Harness reads | Use `GET /harness/turns/{turnID}/state` (`harness.turns.state`) for a bounded persisted Turn status, and `GET /harness/turns/{turnID}/items` (`harness.turns.items`) for 1–500 paged, filtered Timeline Items with `nextAfterSeq`. The former reports committed status and does **not** prove Host assistant-output ACK; use the full `get` snapshot when that proof matters. Nonterminal feed subscription no longer materializes full Timeline. |
| Cancellation | Supply the current revision. Runtime checks descendant Runs and original pending Effects before completing control. Unknown Model, Tool, interaction or remote outcomes need their original evidence before their reservation can be released. |
| Interaction continuation | The Host persists the exact response. Runtime admits and records the original business effect under the same Run and Interaction identity. An explicitly reconciled result can advance that Run. The optional read-only `InteractionResponseReconciler` supplies the original outcome. |
| Remote cancellation | A remote adapter owns its original protocol cancellation and receipt. Local terminal projection requires that evidence and the corresponding committed Run result. |
| Create, cancellation and Retry | Create and a definitive negative decision compete on the same permanent Runtime identity. Harness projects a committed decision after an independent Host write or restart. Retry checks its predecessor in the native creation transaction, including unmetered Runs. An absent Run or unknown Create response cannot qualify a replacement. |
| Approval and allowance | Runtime checks the expected revision and original checkpoint or paused budget. Harness projects the journaled approval and committed allowance. A delivery acknowledgement or product Item cannot authorize an external send. |
| Errors and retry | Branch on HTTP status and `error.code`, retain `requestID` for diagnostics, and treat messages as explanatory text. The client reconnects feeds; ordinary requests do not acquire automatic retry/idempotency guarantees. |
| Authorization | The host controls enabled routes and access. Owner-only Run authorization is the default when no custom authorizer is supplied. A denial may be rendered as not-found. |

The [reviewed JSON fixtures](../contracts/agent-runtime/v1/fixtures/manifest.json)
cover running/waiting/completed and A2A snapshots, checkpoint/result envelopes,
empty/nonempty event pages, cancellation, errors and terminal Run feed events.
Go serializes the public DTOs and compares them with those files, then validates
the result against OpenAPI schemas. The release gate compiles the same JSON
literals against the **packed** TypeScript declarations and exercises actual
client reads, cancellation, error decoding and terminal SSE consumption using
the packed ESM entrypoint. Error envelopes are tested through `RuntimeAPIError`;
they do not introduce a separate public TypeScript DTO.

## PR #164 persistence cutover

1. Pin the root module and client archive to the same candidate. Rehearse the
   cutover with the previous writer and a recoverable backup, including its
   waiting Runs, unresolved external operations, product projections and queue.
2. Stop admitting work to the previous profile. Drain or quarantine original
   obligations with the previous writer, then quiesce its workers and projection
   consumers. Preserve the original data and external operation identities.
3. Provision a separate profile. Create fresh Runtime v18 and Harness v5 SQLite
   files using their `CreateNew` entry points. For PostgreSQL call
   `postgres.Migrate(db)` and, if using Harness, `harnesspostgres.Migrate(db)` on
   fresh storage. The Runtime verifier refuses earlier layouts, including drafts
   with the same SQL column names and different durable operation evidence.
4. Construct the target stores. Check that a waiting continuation can recover,
   native events and outbox delivery can be read, and the matching product
   projection and HTTP client work before reopening traffic.
5. Retain the old profile with its matching binaries. If returning traffic to
   the previous version, first reconcile unresolved effects from the target
   cohort using their original identities.

Run the real PostgreSQL checks for repeated initialization of the current
profile, recovery of existing Runs and outbox, and refusal of retired schemas
with their original records intact.

## Changing a contract

Run `make check` for Go tests, route/OpenAPI/fixture agreement, TypeScript checks,
README examples and external consumers. `node scripts/check-release.mjs` runs
the clean-consumer subset with `GOWORK=off`; Go test dependencies must not include
the Gaoge host. `make integration` adds the real-engine recovery and migration
checks described in the [reliability evidence map](reliability.md).

Review fixture and consumer changes as public API changes. If a signature,
required method, wire field/type, error/status behavior or persisted format
must change, document the before/after behavior and caller/data migration in
`CHANGELOG.md`. Do not automatically regenerate fixtures to make a failing
check pass. Preserve existing examples unless their intentional change has
been reviewed.

These selected checks complement existing behavioral and conformance suites.
They are not an exhaustive snapshot of every exported Go symbol, every feature
payload, every Harness HTTP response, or every historical release. They do not
establish live-provider exactly-once behavior, zero-downtime upgrades, or a
SemVer v1 guarantee.
