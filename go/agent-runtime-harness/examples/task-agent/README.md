# Task Agent: evidence, Context and safe Session recovery

For genuinely different deliverable checks (a bounded Go repair with held-out
tests, conflicting-document extraction, and an approval-gated scratch record),
run `go run ./go/agent-runtime-harness/examples/task-agent -mode=acceptance`.
See [the separate acceptance guide](ACCEPTANCE.md). It does not relabel the old
40-case evidence suite or claim real-model quality from scripted fixture passes.

This example completes one synthetic release task through the public
`SessionClient.Prompt` and `SessionClient.Resume` APIs. It looks up a release
dossier, recovers a deep fact from an archived tool result, saves one local
draft, and returns a structured answer. The default mode is deterministic and
requires no network, provider credentials, database or evaluator service.

This is a **developer-only nested Go module**, not a published runtime
dependency. This boundary keeps `go/agent-runtime-harness` independent of
specific Model Provider implementations; the demo itself composes the
standalone Provider module explicitly.

From the repository root:

```sh
go run ./go/agent-runtime-harness/examples/task-agent
go test ./go/agent-runtime-harness/examples/task-agent -count=1
```

A successful default run reports `deterministic_runtime_acceptance`, four model
calls, one lookup, one artifact read, one draft write, the original Run/Turn IDs,
and the verified answer. The release and deployment information are synthetic.

## What actually runs

1. Open a Session with a host-owned `TranscriptSource` and send one stable host
   Turn ID.
2. `lookup_release` returns a large dossier. Its deployment code and window are
   deep in the middle, beyond the beginning and end excerpts.
3. The managed Context preparer archives that exact tool output before sealing
   the next model request. The model receives its precise artifact reference.
4. `read_context_artifact` queries `RELEASE R-17` and returns a bounded excerpt
   from that archive. The model extracts the facts and calls `save_draft`.
5. The local draft is appended and its Tool receipt is committed through the
   fenced Kernel Store. A deliberate Store fault then interrupts the host.
6. Before that committed-receipt ACK failure returns, an independent Runtime
   attempts acquisition. The active original physical scope rejects it with
   `ErrChildExecutionBusy`; the complete source, grant, lease and counters stay unchanged.
7. Runtime-owned bounded Context finishes its actual callback lifecycle and
   retires the known scope. Construct a new model instance, Agent Runner,
   Harness Runner and Session with `Transcript: nil`. One immediate `Resume`
   consumes the original result and completes the same Run and Turn, with no TTL wait.
8. The oracle verifies the result. A repeated terminal `Resume` makes no calls.

The draft handler deliberately does **not** deduplicate writes. A repeated
execution would append a second draft and fail acceptance, so idempotent fixture
behavior cannot hide a replay bug. It writes only to an in-memory test ledger;
it does not deploy, publish, send a message or modify repository files.

## Explicit composition

`compose.go` shows the host-owned assembly without adding an SDK factory:

- Kernel Store and Harness Store are separate dependencies.
- The archive reader is registered in the Tool registry and explicitly granted
  in `ConfigSnapshot.ToolKeys`, with its policy snapshot. The historical two-case
  baseline keeps the exact reader. The quality suite opts into a separate
  candidate-aware Tool definition to recover from ambiguous or misspelled search
  queries without automatically selecting a target record. Candidate hints are
  bounded, scoped to the original artifact and must be followed by an exact
  read before a draft can pass the Oracle.
- The opt-in quality experiment may select `qualityTreatment=generic-navigation-v1`
  from the Host input via `quality-generic` / `pilot-distractor-generic`.
  It changes only instruction wording; the original quality treatment is the
  default and its complete dataset hash remains unchanged. Both must still
  obtain exact original evidence and meet the same strict Tool/Recovery Oracle.
  The standalone `compare-treatment` command is an offline, same-clean-revision
  matched-workload comparison, **not** a real-model performance claim. See the
  [Q0–Q2 candidate](../../../../docs/audits/2026-11-16-agent-quality-q0-q2-candidate.md).
- The model-window resolver accepts only the exact configured model. Scripted
  mode declares a 16,384-token synthetic capacity. Live mode requires the host
  to supply the selected model's documented capacity.
- `ContextPolicy.MaxInputTokens = 8192` remains the historical two-case
  service ceiling. The separate `evidence-40-v1` suite uses 32,768 so an
  otherwise valid encrypted reasoning replay does not routinely exhaust the
  conservative serialized-byte fallback before the next model dispatch.
  The full dossier still requires compaction. Neither limit is the model's
  context capacity or an exact Provider-tokenizer measurement.
- Managed preparation is the last pre-intent projection. Rehydration middleware
  restores committed Context during execution recovery.
- Native `RunExecution` sets an owner and lease, with bounded model/tool calls.
- `ConfigSnapshot.MaxModelOutputTokens` freezes the per-call output ceiling
  before Context preparation. The named Model middleware observes calls and
  can further tighten that ceiling. `ReservedOutputTokens` reserves context
  space; it does not set the provider limit on its own. This advanced example
  retains explicit composition for custom archive/navigation instrumentation;
  ordinary tool sessions can use [OpenAgentSession](../../../../docs/agent-session.md).

The service ceiling must still leave room for the selected model's Tool
schemas, instructions and retrieved evidence. Making it too small can archive
the reader's result again or fail admission; increasing the provider capacity
alone does not raise the separate service ceiling. The historical 8,192 ceiling
replaced the earlier 6,144 baseline profile. The evidence-quality suite now
uses a separate 32,768 limit after its first real pilot encountered a local
`context_budget_exceeded` in the presence of stateless reasoning replay.
The model's own effective input limit remains binding. These distinct policies
are included in dataset hashes and measurement profiles; cross-budget results
are not comparable.

## Oracle and correctness boundary

The oracle checks source facts against the structured answer and the one saved
draft; the exact original dossier in the persisted artifact; an actual deep
query result with a matching content hash; the compacted model-visible lookup;
the output ceiling; and unchanged Run/Turn identities and tool counts after
recovery. Tests also change the source facts and reject an otherwise valid JSON
answer containing an invented deployment code.

The scripted model has no cursor or access to the source fixture. It derives
each action from the model-visible request, including after reconstruction.
These tests establish deterministic runtime behavior. They do not measure how
well a real model chooses tools or solves an unfamiliar task.

The default example reconstructs runners **within one process**, using shared
memory stores and a controllable Store clock. It does not demonstrate survival
of memory-store process loss. Production recovery uses the storage adapter's
authoritative time and durable data; application code cannot advance that clock.

For storage and crash evidence, use the existing integration gates:

- `TestRealPostgresNativeEffectAcrossProcessExit` uses separate processes and
  real PostgreSQL Kernel and Harness stores to recover model and Tool effects.
  [Native Effect process test](../../../../integration/continuation-e2e/native_effect_process_real_test.go)
- `TestRealPostgresAutoWorkingStateAcrossProcessCrash` recovers the invoice
  task and its frozen working-state summary after a process exit.
  [Working-state process test](../../../../integration/continuation-e2e/auto_working_state_recovery_real_test.go)
- `go/agent-runtime-sqlite/recovery_test.go`,
  `TestAgentCrashAndResumeInNewProcess`, covers Agent crash points with
  SQLite.

This example interrupts **after a known committed Tool receipt**. It does not
claim exactly-once external effects across a crash before that receipt.
An unresolved native Tool dispatch requires the existing outcome reconciliation
path; blindly replaying the handler would violate that boundary.

## Interactive real-model baseline

From the repository root, run:

```sh
python3 scripts/run-agent-baseline.py
```

This is the repeatable path for collecting an initial real-model baseline.
Enter a Responses or Messages base URL or complete endpoint, exact model ID,
documented context window and task output budget. The launcher expands only
root and `/v1` base URLs, preserves gateway prefixes, and shows the final request
URL before key entry. The script builds this example before
requesting a hidden API key, then runs a native-schema probe; OpenAI also runs
up to two side-effect-free SSE Tool/replay calls before the two fixed data
variants with explicit repetitions. Successes, failures and incomplete runs are
saved under `artifacts/agent-baselines/` with source/configuration metadata,
measured durations, usage coverage and separate oracle/recovery observations.
Preflight failures show the captured, credential-redacted HTTP response body and
the SDK's extracted answer directly, and save both in JSON/Markdown reports.
No additional debug flag is required. Task failures likewise show the last
provider HTTP response that the adapter actually consumed, with physical request
count and safe redaction of `reasoning.encrypted_content`. An observed response
may precede a later local failure; do not assume it is causal. Partial captures
and truncation are marked; HTTP status, response kind and safe failure categories
remain separate facts.
Failed OpenAI schema probes also report bounded request/response structure
observations from that same call. Original validation and request counts are
unchanged. Use
`python3 scripts/run-agent-baseline.py retry <report.json>` to reuse a saved
public configuration and enter only a fresh key for a new measured run.
Use `retry <report.json> --repetitions 1` to diagnose with only two task samples. No real service is invoked
by ordinary test gates.

See the [baseline guide](../../../../docs/agent-model-baseline.md) for the input
contract, offline comparison command, credential boundary and scope of the
in-process recovery evidence.

## Optional real model smoke

Live mode runs the same synthetic task and oracle with a real provider. It is
explicitly opt-in and is not run by package tests or `make check`. Configure
the provider key in the host environment, and select a model that supports the
adapter's strict JSON output contract and local Tool calls. Unsupported
capabilities fail explicitly; there is no prompt-only structured-output fallback.

For an OpenAI model selected by the host:

```sh
go run ./go/agent-runtime-harness/examples/task-agent \
  -mode=live -provider=openai \
  -model="$GAOGE_MODEL" \
  -context-tokens="$GAOGE_CONTEXT_TOKENS" \
  -max-output-tokens="$GAOGE_OUTPUT_TOKENS"
```

The provider constructor reads `OPENAI_API_KEY` only in live mode. Use
`-provider=anthropic` with `ANTHROPIC_API_KEY` for the Anthropic adapter.
Supply the actual selected model's documented window and an explicit output
ceiling, leaving at least 8,192 input tokens. No real model or window is guessed.

A successful live run reports `live_model_task_smoke`. It is evidence for one
task/configuration, not a general model-quality score or ranking. Tool misuse,
missing evidence, a wrong answer, a provider error or inability to finish after
recovery fails this smoke. Real repeated quality evaluation can reuse
`agent-runtime/evaluation`'s existing Target/Evaluator and dataset contracts;
this example adds no new evaluation framework.

### Recovery observation v2

`evidence-draft-recovery-v2` / `in-process-known-receipt-continuation` measures
`LeaseBlocked` while the original callback is actually in flight, after the
receipt commit and before its injected ACK error returns. It does not promise
a post-return lease conflict. The fourth Model call and original result oracle
are unchanged. This is in-process Memory reconstruction, not a durable process
restart or provider idempotency guarantee. Ordinary opaque Context failures
remain Unknown and cannot be released by advancing a clock.
