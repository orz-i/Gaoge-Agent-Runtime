# PR #164 local cutover

The implementation candidate is `459e14cd30d2737b507722cdfd0d4515878e6233`.
The counting and task baseline is `7c7e498d3f6e0c29edec2c0be523ea5ba23d8214`.
This record follows the [architecture decision](../adr/0020-agent-centric-runtime-hard-cut.md)
and the [consumer migration contract](../breaking-changes.md#pr-164-agent-centric-runtime).

## Execution and reduction

The same Agent Runner drives root and local child Runs. The Host fixes the
Agent selection, authorization and product identity. Resume, cancellation,
retry predecessor eligibility and approval consume original Run and Effect
facts under the native transaction. Harness projects Turns, Invocations and
Items from those facts. A remote adapter authenticates its own protocol
outcome. An exact native decision can explain a child that never acquired a
remote shadow. An existing remote shadow still requires protocol evidence.

The old executable Middleware, Managed recovery, whole-Agent callback,
Grant, Transfer, Settlement and Retirement machinery was removed from active
paths. The remaining references to old schema identities support refusing old
data. SQLite uses Runtime v17 and Harness v5. PostgreSQL checks the v17 Effect
shape. Full model responses live in the original Effect. A shared budget
retains bounded settlement qualification, metering and original Hosted quota
evidence. CAS, leases, unknown-effect quarantine and external verification
still guard original execution. No in-place data conversion was executed.

| Git-tracked Go production | Baseline | Candidate | Reduction |
| --- | ---: | ---: | ---: |
| Runtime | 36,774 | 26,813 | 9,961 |
| Harness | 22,456 | 14,309 | 8,147 |
| Runtime and Harness | 59,230 | 41,122 | 18,108 (30.57%) |
| `go/` | 102,480 | 79,178 | 23,302 (22.74%) |
| Whole repository | 102,838 | 79,536 | 23,302 (22.66%) |

The counts include blank and comment lines and exclude `*_test.go` and the
`examples`, `conformance` and `testdata` directories. Core is 339 lines below
the 41,461 gate. Including `testdata` as in the handoff adds 101 lines to each
`go/` total and leaves the Core and net counts intact. Across Kernel Store
interfaces, unique public methods fell
from 37 to 17 and interface definitions from 15 to 3. The mandatory Store
itself went from 5 to 13 methods by incorporating required operations. Agent
Runner public methods fell from 36 to 22. Harness Store has 27 methods, down
from 29. SessionClient has 15 methods, up from 13 with `Steer` and `Subscribe`.
The raw Git diff with rename detection off records +5,864/−29,166 production
Go lines, +10,811/−31,996 `*_test.go` lines and +1,475/−18,124 lines in
non-test Go fixtures and conformance support. The native matrix now asserts
physical admission, receipt, consumption, cancellation, quota and recovery
at the original operation across the backends.

## Local validation

Go 1.27.4 on Windows amd64 passed formatting, dependency tidy, build, vet,
lint, the Go vulnerability scanner and the repository Fast profile. The
TypeScript static, build and coverage checks passed. The pnpm audit reported
no known vulnerabilities. The 160 Python baseline tests passed in WSL with
POSIX file modes. Policy metadata tests used WSL and the Windows CLI fixture.
The 15-module Go statement coverage union is 79.09% against the 70% floor.
TypeScript coverage is 87.45% for statements and 91.66% for lines. The Go
coverage union used the passing WSL profile for `task-agent` after the
concurrent Windows run hit that suite's deadline. The Provider profile came
from the earlier verified tree with identical Provider source and tests.

Local external-service runs passed the PostgreSQL and Redis integrations,
continuation process tests and OTLP export to an OpenTelemetry Collector.
The collector received Run and Model spans, operation counts and Model token
usage. SQLite race tests exercised native reopen, encrypted profiles,
admission rollback and previous profile refusal. The clean-consumer check
validated the local source cohort and packed TypeScript SDK.

The run used the repository `go-workspace.mjs` and `ci-fast.mjs` entry
points, `ci-consumers`, `pnpm audit --audit-level moderate`,
`run-integration.mjs --external-services` and
`run-otel-integration.mjs --external-services`. Coverage modules used
`go test ./... -count=1 -covermode=atomic -coverpkg=./...` and the
repository's statement coverage reporter with its existing threshold.

The race matrix passed across all Go modules. The Windows `task-agent`
retry used `go test -race ./... -count=1 -timeout=20m` and completed in
887 seconds. The initial parallel attempt hit the default package timeout.
Unchanged race and integration inputs reused earlier passing runs. The
candidate reran the affected SQLite package, updated fixtures and profiles.

## Task outcomes and writes

The same `task-agent -mode=acceptance` fixture passed all seven tasks on the
baseline and candidate. All oracle checks, output digests and per-case Model
and Tool call counts matched. This uses scripted model responses.

| Workload | Baseline WAL bytes | Candidate WAL bytes | Reduction |
| --- | ---: | ---: | ---: |
| SQLite, 51 Model and 50 Tool calls, 1 KiB payload | 39,280,112 | 22,103,832 | 43.73% |
| PostgreSQL, 100 Model steps | 9,703,544 | 1,933,648 | 80.07% |
| PostgreSQL, 200 Model steps | 35,111,744 | 4,792,040 | 86.35% |

`BenchmarkSQLiteLongAgentWAL` used a private SQLite profile. The table uses
the median of three runs per version and the benchmark checks reopened state.
The median Go allocation bytes rose from 662,252,360 to 1,795,167,600 (2.71×).
`TestLongHistoryPostgresWrites` ran each size once on a dedicated PostgreSQL
16 instance, issuing a checkpoint before measuring WAL LSN deltas. The two
revisions used identical fixture code and response lengths. Elapsed times
varied under the local verification workload.

## Actual downstream and review

Both downstream probes resolved 14 Go modules to the exact GitHub origin
commit using temporary module files. The actual `512d3bf` Gaoge-Agent-Server
worked in an isolated checkout after a small Session API migration. Its race
suite passed real HTTP, actor and tenant scope, read-only reopen and real
PostgreSQL subprocess interruption before the receipt and after Runtime
completion but before Host projection. The active Gaoge monorepo at `3fbfc8c1`
failed to compile at its import of `agent-runtime/adapters/continuation`.
The current Host also uses the retired Managed and physical control APIs.
Its migration needs native Scheduler registration, original Model and Tool
outcome reconciliation, Host-only approval and selection, and a fresh desktop
storage profile. The formal downstream trees and pins were left intact.

An independently run local technical review gave GO for the exact candidate,
including focused race checks for lost child Interaction acknowledgements,
uncreated remote child cancellation and 100 repeats of both late-receipt
fixtures. This is a technical peer result. The current downstream migration
and formal member acceptance are open. PR #164 remains a draft.
