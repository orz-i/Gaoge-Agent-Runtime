# PR #164 local cutover

The original cutover candidate was `459e14cd30d2737b507722cdfd0d4515878e6233`.
The counting and task baseline is `7c7e498d3f6e0c29edec2c0be523ea5ba23d8214`.
This record follows the [architecture decision](../adr/0020-agent-centric-runtime-hard-cut.md)
and the [consumer migration contract](../breaking-changes.md#pr-164-agent-centric-runtime).
The [Tool Effect follow-up](#tool-effect-identity-follow-up) records the v18
candidate and its focused reacceptance. The [final v18 reacceptance](#final-v18-reacceptance)
binds the subsequent receipt and Kernel corrections to a single candidate.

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
data. The original candidate used Runtime SQLite v17, Harness SQLite v5 and
the PostgreSQL v17 Effect marker. Full model responses live in the original
Effect. A shared budget retains settlement qualification, metering and
original Hosted quota evidence. CAS, leases, unknown-effect quarantine and
external verification still guard original execution. No in-place data
conversion was executed.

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
concurrent Windows run hit that suite's deadline. The Provider profile was
regenerated with race and coverage enabled on the implementation SHA. All
15 profiles in the union use that SHA.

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
Both the fresh detached verification checkout and reused race and coverage
records use the implementation SHA. Previous different-SHA race, static,
consumer and external-service records were replaced by fixed-SHA runs.
Formatting used the same Go files in batches to fit the Windows command-line
limit in the detached checkout.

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

The Memory `examples/long-run` fixture ran both exact revisions on Windows
amd64 with Go 1.27.4, `-payload-bytes=1024` and `-replay-bytes=0`.

| Steps | Cumulative logical state bytes | Cumulative serialized Memory state bytes |
| ---: | ---: | ---: |
| 100 | 88,126,596 → 77,234,883 | 88,126,596 → 937,157 (−98.94%) |
| 200 | 349,809,882 → 306,736,982 | 349,809,882 → 1,873,761 (−99.46%) |

Each run rebuilt the Runner on the same Memory Store after a lost receipt
acknowledgement, with 101 or 201 Model calls and exactly one execution for
each Tool call. Serialized state counts the full baseline state and the
candidate hot state plus appended history. Effects, budget, event and
allocator bytes are outside that metric. Both candidate samples showed
higher sampled heap and longer elapsed time.

## Actual downstream and review

The historical `512d3bf` Gaoge-Agent-Server passed real HTTP, actor and tenant
scope, read-only reopen and PostgreSQL subprocess recovery after a small
Session migration. The unmodified Gaoge monorepo at `3fbfc8c1` failed to
compile against the candidate at `agent-runtime/adapters/continuation`.

Gaoge commit `0ab87d3b1e7749c0aa5d3813a721e11cd8c10566` switches that Host to
the native Agent, Scheduler and original outcome ports. Its effective Go
module graph resolves the Runtime cohort to `459e14cd30d2737b507722cdfd0d4515878e6233`
at the GitHub origin. All 75 changed paths and all 511 recorded test input
files match the independently tested snapshot byte for byte. Its fingerprint
before commit was `53acb50a958219949082c369f17fa13e7f9ff52548cc9de2a56ae35ef015f9ee`.
[Gaoge PR #110](https://github.com/orz-i/Gaoge/pull/110) carries that commit.

The supplied WSL Cloud run passed 134 tests with real PostgreSQL and Redis.
The independent Go 1.27.4 WSL replay passed 133 of those cases and then passed
the remaining gateway test, including its 12 protocol subcases, after
restoring the omitted, unchanged backend fixture in the isolated copy. The
combined result covers all 134 cases. Five top-level skips are subprocess
helpers invoked by parent tests. The matrix covers server restart, SSE drain,
child Agents, approval, cancellation, resumption, quota and original receipts.
The independent WSL run used ordinary tests because its environment lacked a
C compiler for Go race instrumentation.

Targeted Windows Local runs passed encrypted SQLite reopen, process recovery,
allowance and child Agents. An independent Windows smoke run on the bound
snapshot passed six tests, including Agent execution, read-only reopen,
desktop profile refusal and both Embedded public consumers. Embedded
Standalone executed a scripted HTTP Model and checked usage. Embedded
Managed public API tests covered authorization, admission, pending reads and
cancellation. Model completion through that public Managed entry remains
unverified. A broader Windows race run had failures. Those cases passed in
WSL and some platform failures also reproduced on the old baseline. Cutover
uses a fresh PostgreSQL schema and desktop profile while preserving old data
for its original writer.

An independently run local technical review gave GO for the exact candidate,
including focused race checks for lost child Interaction acknowledgements,
uncreated remote child cancellation and 100 repeats of both late-receipt
fixtures. This is a technical peer result. The adapted downstream now has
commit-bound local evidence. Formal member acceptance and merge authorization
remain open. PR #164 remains a draft.

## Tool Effect identity follow-up

The follow-up implementation is `902f446c470cad5d61f7567fd5f0ba40e574991f`.
Initial Tool Effects and logical Tool budget reservations now use a common
134-character key built from separate Run and Call ID digests. PostgreSQL's
Effect and Run frontier columns remain bounded at 160 characters. The original
Run and Call IDs remain in the request and receipt. A proven no-send keeps the
logical reservation and assigns a distinct bounded key to the next attempt.
Runtime SQLite v18 and the PostgreSQL v18 profile marker reject draft v17
without rewriting original evidence. The Harness SQLite profile remains v5.

The new conformance case passed under race on Memory, native SQLite and real
PostgreSQL. It exercises two Run/Call pairs that previously shared a key, an
original Call ID above 200 bytes, and durable receipt recovery after a lost
acknowledgement. Recovery reconstructs the runner on the reopened store,
preserves the original request and receipt, and consumes the recorded result
without another Model or Tool call. A budget regression also admits both
originally colliding calls against the same ledger and rejects a foreign Run's
key. The core count is 41,144 lines, 30.535% below the original baseline.

The follow-up also passed the Agent, budget, Memory, SQLite, PostgreSQL and
Harness race runs, focused real PostgreSQL Harness delegation and cancellation
checks, and the real PostgreSQL continuation subprocess matrix. Workspace lint
passed. The earlier full cutover matrix above remains bound to v17.

Gaoge was revalidated in an isolated copy of `0ab87d3b1e7749c0aa5d3813a721e11cd8c10566`
with ten Agent Server Go modules verified at the v18 Runtime commit. Its
scratch changes update the SDK pin, the Cloud schema marker and identity and
schema assertions. The Windows Local and Embedded matrix passed all 65 cases
across the original run and a focused retry after updating the remaining
SQLite schema expectation. Two OS-specific or subprocess helper entrypoints
skipped. An independent Embedded Go consumer compiled and ran.
The full WSL Cloud command passed 134 cases with PostgreSQL and Redis AOF.
Five subprocess helper entrypoints skipped as expected. WSL retried using a
read-only module cache after a public proxy TLS timeout. The cache held the
GitHub-origin modules verified at the candidate and Go checked the pinned
module sums. The adaptation patch is against Gaoge PR #110's source. The
verified pin and schema edits were applied in the isolated copy.

## Final v18 reacceptance

The implementation and test candidate is `f73ad026fcc3fdd8a7bdd1519713df469068a14c`.
Memory now copies Effect input and outcome bytes at the write and read boundaries.
External-input delivery and verification reject the reserved no-send outcome
under equivalent JSON encodings. A recorded receipt can settle the original
Effect after a lost acknowledgement. A retry reads that receipt and dispatches
zero new callbacks. Only the existing explicit no-send path can open another
attempt for the same input.

A generic `waiting_input` or `paused_budget` Run with execution epoch zero
can resume using its current revision. The native Agent and remote-shadow
guards, leased Run fencing, and terminal transitions retain their existing
authority checks. The budget pause fixture now acquires a lease and proves
that the sealed allowance CAS revokes it while the Run stays nonterminal.
The same Store contract runs on Memory, SQLite, and real PostgreSQL.

The Git-tracked production count is 26,857 Runtime and 14,309 Harness lines.
The combined 41,166 lines are 18,064 below the 59,230 baseline (30.50%) and
295 below the gate. Across `go/`, the count is 79,222 lines, down from 102,480.

The exact candidate passed Runtime race tests and the three-Store race
regressions for Tool identity and external input. The generic recovery
cases additionally passed on each Store, including an independent Memory
race run. Real-engine runs passed the PostgreSQL Harness, Redis and
continuation subprocess suites. Build, vet, lint, tidy, formatting of all
1,201 tracked Go files, Go vulnerability scan, TypeScript static and coverage
checks, pnpm audit, Python baseline tests, the clean local release consumer
cohort, and the local OpenTelemetry Collector check passed on this candidate.
The 15-module Go union covered 31,435 of 39,853 statements (78.88%, above
the 70% floor). The four pure Go module profiles came from WSL, including
`task-agent`. The other eleven came from Windows, where the SQLite CGO
fixtures could run.

The isolated Gaoge replay used PR #110 commit
`0ab87d3b1e7749c0aa5d3813a721e11cd8c10566` with the v18 adaptation and
a full-SHA Runtime pin. Its 513 frozen inputs were verified across both
platforms. WSL Cloud passed 134 top-level tests with PostgreSQL 16.15 and
Redis 8.10.1 with AOF. Five subprocess helper entries are accounted for by
the test inventory. The first attempt reached its 15-minute suite limit.
The retry ran the whole interrupted test and all remaining entries.
Windows Local and Embedded passed 65 top-level tests with two expected
skips. The original device-commit-order parent passed in a serial retry
after device IPC and polling timeouts in the first attempt. A standalone
Embedded Go consumer also compiled and ran. The replay inventories and
unions were verified against `go test -list`.

All ten Go modules were checked against their exact Git HTTPS origins and
pinned checksums. Public checksum verification succeeded for seven modules.
The public service repeatedly returned upstream GitHub connectivity errors
for the Harness PostgreSQL, Redis and Provider Transport modules. The
isolated adaptation applies cleanly to the official Gaoge branch, which
still pins the v17 implementation. The cutover requires a fresh desktop
profile and PostgreSQL schema. The verified patch SHA256 is
`fd877b50fa46c9bbc8425d56ce83b60f707458a20ba258ce557077e64042d958`.

After the downstream run, an independent technical review of the same
candidate closed the Tool key collision, PostgreSQL key length, raw
Memory receipt and unleased generic Run findings. It traced the lost-ack
and reserved-outcome cases through admission, receipt and consumption and
found no new blocking defect in these paths. The review also traced Harness
commands to the Agent and checked for the removed execution entry points.
The independent reviewers participated in neither production fix.

The Windows SQLite and PostgreSQL Runtime modules and the PostgreSQL
Harness module passed full race runs when run separately. Concurrent
Windows validation exposed a 60 ms lease fixture in the two Runtime
modules. The PostgreSQL failure also reproduced on v17. The expanded
Windows race run still has an evidence gap in `task-agent`. Its isolated
Go fixture reached internal deadlines before Agent execution, and the
package hit the overall timeout. The same module passed its ordinary
coverage suite on WSL. The original before/after WAL and outcome
comparisons in this record remain tied to the earlier v17 candidate.

PR #164 was open in Draft with no check runs on the audited SHA. The
existing strict `main` rules still require `Unit, race, lint, and release
consumers`, `PostgreSQL and Redis integration`, `analyze (go, manual)`,
`analyze (javascript-typescript, none)` and `review`. The corresponding
GitHub workflows remain disabled under the local-validation decision.
The local technical finding closes the scoped defects. AC-09 complete
local qualification, authorized member acceptance and the AC-11 closeout
remain open. Merge still requires explicit user authorization.
[PR #164](https://github.com/orz-i/Gaoge-Agent-Runtime/pull/164)
