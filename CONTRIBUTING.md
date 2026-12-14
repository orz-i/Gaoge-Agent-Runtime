# Contributing

## Development setup

Install Go 1.26, Node.js 24, pnpm 11.22, Docker, and GNU Make. Then install the
workspace dependencies. Python 3.9+ is also required for the interactive Agent
baseline launcher and its offline tests in `make check`:

```bash
pnpm install --frozen-lockfile
```

Use the smallest useful gate while iterating, then run the release-quality
checks before submitting a change:

```bash
make unit       # Go + TypeScript unit tests
node scripts/go-workspace.mjs race --shard=task-agent-focused  # local task-agent feedback
make check      # format/tidy/vet/test/race/lint/build/consumer contracts
make coverage   # repository coverage floors
make integration # real PostgreSQL and Redis recovery/concurrency suites
make security   # govulncheck + high/critical pnpm advisory gate
```

`make security` requires network access to the Go vulnerability database and
npm advisory registry. A network failure is intentionally not treated as a
successful security scan.

CI runs all ordinary Go tests under coverage. Ready PRs with a known scope
outside task-agent and its dependencies use one focused task-agent race job.
Other Ready PRs, main pushes and manual milestones run all four task-agent
race shards. Every other module always gets its full race suite in these runs.
`make beta` runs complete candidate validation including full race, coverage,
security, real backends and consumers. The publisher verifies the accepted
merged tree and public artifacts. Timed entry points include `make ci-static`
and `make ci-consumers`.
`node scripts/go-workspace.mjs race --shard=sqlite` reproduces one complete shard.
See [CI governance](docs/ci-governance.md) for coverage-union validation, cache
scope, timing evidence, and the staged PR-description cutover. Run coverage
shards sequentially in one checkout: each owns the `coverage/go` report directory.
Draft PRs use the separate **Fast CI (Draft task feedback)** result: static,
consumer, security, native/affected contracts and targeted Race checks. The
required Full aggregates intentionally do not pass in Draft. Mark the PR Ready
for the complete merge gate, or dispatch a separately named non-merge Full
milestone. Full and Release retain all checks; the impact report can add Fast
tests but cannot waive a Full requirement. See the CI governance profile and
QUAL handoff before accepting intermediate tasks.

## Architecture rules

Read [docs/architecture.md](docs/architecture.md) before changing package
boundaries. In particular:

- preserve deterministic replay, idempotency, revision CAS, and durable wakeup
  boundaries;
- keep Kernel independent of host, protocol, provider, persistence, and
  telemetry SDKs;
- keep feature semantics in the owning feature package;
- make background workers, migrations, credentials, and policies explicit host
  composition;
- do not make observability a correctness dependency.

## Public contract changes

Treat these as compatibility-sensitive changes:

- exported Go constructors, required interfaces, and public types;
- HTTP routes, status/error behavior, OpenAPI schemas, and JSON fixtures;
- TypeScript public declarations and runtime behavior;
- persisted records, migration semantics, queue/feed recovery behavior;
- release module membership or version alignment.

Update tests and the changelog for intentional contract changes. If callers or
persisted data require migration, add a concrete upgrade note under
`docs/releases/`. Do not regenerate fixtures merely to make a failing contract
test pass.

## Evidence by change type

| Change | Minimum evidence |
| --- | --- |
| Kernel/feature state machine | focused unit tests; race tests for concurrent paths |
| Store/queue/feed adapter | conformance tests plus real-engine integration where applicable |
| HTTP/TypeScript wire contract | OpenAPI + fixture + packed consumer checks |
| New Go module/public API | `contracts/consumers/go` fixture and release-boundary update |
| Telemetry | content-safety/cardinality tests and provider-lifecycle boundary docs |
| Dependency/tooling | lockfile update, quality gates, vulnerability audit |

## Commits and releases

Use Conventional Commits and keep commits focused so behavior, tests, and
release metadata can be reviewed independently. Beta releases use one root Go
module tag with the TypeScript archive. The task-agent example and Provider
Transport have separate module lifecycles. See [docs/releasing.md](docs/releasing.md)
for the tag and release workflow.
