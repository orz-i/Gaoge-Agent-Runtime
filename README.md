# Gaoge Agent Runtime

> **BREAKING CHANGE (introduced in beta.24):** Team, GroupChat and Dynamic Workflow
> orchestration are deleted across Go, Harness, HTTP, TypeScript and contracts.
> **Only Agent/SubAgent orchestration is supported.** There are no compatibility
> facades or replay of obsolete in-flight Runs. See
> [migration instructions](docs/breaking-changes.md) and
> [ADR 0018](docs/adr/0018-subagent-only-orchestration-hardcut.md).
> Model dispatch and pre-intent preparation have additional breaking contracts;
> see [ADR 0010](docs/adr/0010-prestable-model-dispatch-contract.md).

> **Execution authority hard cut (introduced in beta.24):** qualified local Root
> and Named Agent execution uses the original Runtime Store for identity,
> admission, accounting, receipts and recovery. Host selection and product
> projection remain separate. Stop old writers and follow the
> [SQLite v11 / PostgreSQL cutover instructions](docs/breaking-changes.md#native-accounting-table-sqlite-v11).

Gaoge Agent Runtime is a framework-neutral runtime SDK for durable, tool-using
agents. It separates the deterministic run state machine from optional agent,
harness, HTTP, protocol, and persistence capabilities.

This repository is the canonical public source. The current development cohort
targets **v0.1.0-beta.30** (candidate). See the [candidate notes](docs/releases/v0.1.0-beta.30.md)
and the [previous beta.29 notes](docs/releases/v0.1.0-beta.29.md).

## Packages

| Package | Purpose | Beta support |
| --- | --- | --- |
| `go/agent-runtime` | Kernel, Agent/SubAgent loop, Handoff/Delegation, tools, context, queues, evaluation | Supported |
| `go/agent-runtime-provider` | Optional OpenAI/Anthropic provider adapters and explicit router | Candidate (next prerelease) |
| `go/agent-runtime-harness` | Durable turn orchestration, interactions, timelines, delegation | Supported |
| `go/agent-runtime-http` | HTTP v1 handlers and SSE feeds | Supported |
| `go/agent-runtime-postgres` | Kernel and run-relation stores | Supported |
| `go/agent-runtime-sqlite` | Experimental embedded SQLite Kernel / RunRelation Store | experimental; production/device NO-GO |
| `go/agent-runtime-harness-postgres` | Harness and Context V2 store | Supported |
| `go/agent-runtime-harness-sqlite` | Embedded Harness and context store | Experimental |
| `go/agent-runtime-redis` | Durable continuation queue and run feed | Supported |
| `go/agent-runtime-mcp` | MCP client, registry, and transport adapters | Supported |
| `go/agent-runtime-otel` | Content-safe OpenTelemetry tracing and metrics adapter | Supported |
| `go/agent-runtime-a2a` | Explicit A2A v1 plugin, client/server edge, and durable shadow runs | Supported in Beta.2 |
| `go/agent-runtime-acp` | Agent Client Protocol v1 adapter | Beta |
| `ts/agent-runtime-client` | Dependency-free TypeScript HTTP v1 client | Supported |
| `contracts/agent-runtime/v1` | OpenAPI and capability contracts | Supported |

### Independently versioned protocol module

[`go/provider-transport`](go/provider-transport/README.md) contains the 38
host-neutral provider wire adapters, physically extracted from the former
`agent-runtime-provider/transport` package. It has no execution SDK dependency
and its own `VERSION` and module tag namespace. It is tested in this workspace
but is **not** part of the synchronized Runtime release cohort. Its initial
`v0.1.0-beta.1` is an unreleased candidate; this change creates no release tags.
See [the extraction decision](docs/adr/0019-independent-provider-transport.md).

## Install

For a release containing the single root module, set `VERSION` to the published
Beta version without the leading `v` and install the matching client archive.

```bash
go get "github.com/orz-i/Gaoge-Agent-Runtime@v${VERSION}"
pnpm add "https://github.com/orz-i/Gaoge-Agent-Runtime/releases/download/v${VERSION}/orz-i-agent-runtime-client-${VERSION}.tgz"
```

Prereleases are distributed through Go module tags and GitHub Release archives.
The npm registry is reserved for stable releases; Beta publication does not
require npm credentials.

### Go module convergence

The 13 Beta Go modules now share one root module and one `vX.Y.Z-beta.N` tag.
To upgrade, replace all `github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime*`
requirements in `go.mod` with one `github.com/orz-i/Gaoge-Agent-Runtime`
requirement at the chosen version, then run `go mod tidy`. Keep every Go import
path as written. The task-agent example and Provider Transport remain separate
modules. See [the migration steps](docs/breaking-changes.md#go-module-convergence).

## Quickstart: a tool-using Agent Session

Run the offline quickstart from this source checkout:

```bash
go run ./go/agent-runtime-harness/examples/agent-session
```

```text
release-1: Release checks: 12 passed, 0 failed.
release-2: Previous answer: Release checks: 12 passed, 0 failed.
```

The first Turn calls one local Tool and the second uses the answer stored in the
Host's transcript. The fixture model and Memory Stores need no credentials and
do not survive process exit.

Use `harness.OpenAgentSession` for both text-only and local-Tool Sessions. Pair
each selected Tool with its Host policy in `LocalTools`, provide a verified
model window and a positive per-call output cap, and explicitly grant archive
reads only when needed. See the [Session guide](docs/agent-session.md) for
setup, existing-Turn recovery, and migration from deprecated constructors.

For custom approval, delegation or recovery wiring, see the
[advanced task guide](docs/agent-task-workflow.md). For a single Run without
Sessions, see the [low-level `agent.Runner` example](go/agent-runtime/examples/quickstart/main.go).

### Task and recovery checks

For an interactive real-model baseline, run
`python3 scripts/run-agent-baseline.py`; enter the endpoint, model and hidden
API key locally. The [baseline guide](docs/agent-model-baseline.md) explains
fixed tasks, repeatable reports, comparison and recovery limits. The optional
[40-case Agent effect benchmark](docs/agent-effect-benchmark.md) uses
`make agent-quality-calibrate` for offline Oracle calibration and
`make agent-quality-probe` for bounded real-provider preflight only,
`make agent-quality-pilot` for one fixed real Agent task (`code-01`), and
`make agent-quality` for separately authorized 40-case real-model sampling.
Probe-only and single-pilot reports cannot be mistaken for complete task scores. The suite measures
one evidence task family, not general Agent intelligence.

For read-tool/session task regressions, use the offline
`make agent-quality-regression` gate. To review a saved real-model report without
another Provider call, use `review-quality PATH_TO_EXISTING_REPORT.json` with
the baseline launcher; see [task-outcome governance](docs/agent-quality-governance.md).

For optional running-task user input, see
[safe-point inputs and independent reads](docs/run-inputs-and-parallel-reads.md).
Run `go run ./go/agent-runtime-harness/examples/steering-session` for the complete
local Host path, or add `-interactive` to enter the displayed correction while
the first lookup is running. It uses only synthetic fixtures and Memory Stores.
For replay-heavy public-history allocation measurements, use the report-only
`make benchmark-agent-history` target; this does not change persisted history
or claim production latency improvements.
For actual multi-step execution/state growth and known-receipt recovery, run
`go run ./go/agent-runtime/examples/long-run -steps=100 -payload-bytes=1024`;
the [measurement guide](go/agent-runtime/examples/long-run/README.md) distinguishes
logical submitted bytes, sampled heap, resume startup and remaining work.
For independent delivery checks across code/document/approval tasks, run
`go run ./go/agent-runtime-harness/examples/task-agent -mode=acceptance`.
The [acceptance guide](go/agent-runtime-harness/examples/task-agent/ACCEPTANCE.md)
separates fixture passes from the explicitly authorized actual-model pilot path.

The [TypeScript client guide](ts/agent-runtime-client/README.md),
[observability guidance](docs/observability.md), and
[deployment boundary](docs/deployment.md) cover host integration.

### OpenAI / Anthropic Model Providers

The optional `go/agent-runtime-provider` package implements the existing `model.Client` contract
against OpenAI Responses and Anthropic Messages. `provider.NewRouter` selects
explicitly registered vendors using names such as `openai/gpt-4.1` or
`anthropic/<model-id>` without changing Kernel or Agent state ownership.
The adapters support local JSON Tool calls, response receipts and streaming.
They require host-supplied API keys; no external credentials are bundled.

```bash
cd go/agent-runtime-provider
GAOGE_PROVIDER=openai GAOGE_MODEL=gpt-4.1 OPENAI_API_KEY="$OPENAI_API_KEY" \
  go run ./examples/providers "Echo hello and report the result"
```

See [provider adapters, supported capabilities, and limitations](docs/provider-adapters.md).

Third-round optional strict JSON Schema outputs let callers freeze a model-specific
`OutputContract` into a durable Agent Run or Harness `ConfigSnapshot`. OpenAI
Responses and Anthropic Messages map the same provider-neutral contract to
their native schema format. Unknown models, invalid schemas and failed
completion validation never downgrade to prompt-only JSON. See
[Model Capability and Structured Output governance](docs/model-structured-output-governance.md).

### Session and Context governance

The [Session handle](docs/agent-session.md) exposes `Prompt`, complete `Load`,
bounded `LoadState`, paged `Timeline`, `Refresh`, and explicit `Resume` over the existing durable
Session/Turn Store. A reopened Session can resume its original Agent Turn from
persisted state without reading the Host transcript again.
A trusted pre-intent model request preparer can inject the Context Window
without changing a persisted model intent on restart. A separately opt-in
managed preparer estimates routed model-window pressure and archives removed
history as durable, retrievable Context artifacts; unknown token limits and
unsafe compaction fail closed. Admitted Turn inputs, Context and execution
allowances are frozen before persistence; external Tool and Host Interaction
effects with unknown outcomes cannot be blindly replayed. No additional Session authority
or database schema is introduced. See [Session and Context governance, composition and limits](docs/session-context-governance.md)
and the [pre-stable hard-cut notes](docs/breaking-changes.md).

### Explicit Host composition

The Runtime SDK does not parse Host configuration or own a dependency-injection
container. The Host chooses the Store, Model, Tool and telemetry adapters and
constructs the components directly:

```go
runtime, err := kernel.New(kernel.Dependencies{Store: store})
if err != nil { return err }
agentRunner, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: modelClient})
if err != nil { return err }
_ = agentRunner // StartRun uses this explicitly constructed Agent.
```

Any YAML/JSON configuration, environment variables, secret resolution and
Worker Start/Close ordering are responsibilities of the Host application.
The SDK does not provide a generic Feature registry, configuration bootstrap
or worker lifecycle orchestrator. See [quickstart](go/agent-runtime/examples/quickstart/main.go).

## Compatibility

| Dependency | Tested baseline |
| --- | --- |
| Go SDK module | 1.26.12+ on the 1.26 line, or 1.27.5+ on the 1.27 line |
| Go contributor workspace | 1.27.5+ (`go.work`, security-patched standard library) |
| Node.js | 24 LTS or newer |
| pnpm | 11.22 |
| PostgreSQL | 16 |
| Redis | 7 and 8 |
| Agent Runtime HTTP | v1 |

Beta releases may make source-incompatible changes between prereleases. The
HTTP v1 contract and persisted record migrations will always receive an
explicit changelog entry and upgrade note.

The [integration contract](docs/integration-contract.md) defines module/client
version alignment, persistence and host responsibilities, HTTP recovery rules,
and the executable consumer checks. HTTP `v1` is a protocol namespace, not a
claim that this Beta SDK has reached SemVer v1 stability.

The TypeScript package declares Node.js >=20 for consumers. Node.js 24 LTS+
above is the tested contributor/release baseline, not a test result for every
version accepted by the package's engine range.

## Verify from source

```bash
pnpm install --frozen-lockfile
make check
make coverage
make security
make integration
```

`make coverage` enforces the repository coverage floors and writes Go and
TypeScript coverage reports under the ignored `coverage/` directories.
`make security` runs `govulncheck` across every Go module and fails on high or
critical pnpm advisories; it requires network access to the Go vulnerability
database and npm registry. `make integration` starts isolated PostgreSQL and Redis containers and runs the real-engine concurrency/recovery suites. `make integration-otel` separately runs the pinned OpenTelemetry Collector trace/metric gate so telemetry infrastructure cannot mask store/queue recovery evidence. See the
[reliability evidence map](docs/reliability.md) for failure boundaries,
reproducible checks, and remaining coverage limits.

## Project policy

- [Architecture](docs/architecture.md)
- [Accepted Minimal Agent Runtime architecture (ADR 0008; staged implementation)](docs/adr/0008-minimal-agent-runtime-architecture.md)
- [Accepted Kernel minimality reassessment (ADR 0009)](docs/adr/0009-minimal-kernel-complexity-reassessment.md)
- [Experimental local SQLite Kernel Store (bounded Stage 1–6 engineering)](go/agent-runtime-sqlite/README.md)
- [Durable external Tool waits (P1 local candidate)](docs/external-tool-wait.md)
- [Beta support policy](SUPPORT.md)
- [Security policy](SECURITY.md)
- [A2A product integration and support matrix](docs/a2a.md)
- [Contributing](CONTRIBUTING.md)
- [Changelog](CHANGELOG.md)
