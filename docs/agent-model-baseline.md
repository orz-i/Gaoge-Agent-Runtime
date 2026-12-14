# Real-model Agent baseline

This source-checkout workflow runs the existing
[task-agent](../go/agent-runtime-harness/examples/task-agent/README.md) against a
host-selected model and saves both successful and failed observations. It adds
no SDK factory, provider fallback, evaluator service or persistence authority.

## Run locally

The historical default remains a **two-case** baseline. For the separate
optional 40-case, five-group evidence/Tool/Context/recovery benchmark see the
[Agent effect benchmark guide](agent-effect-benchmark.md). Run
`make agent-quality-calibrate` for offline scripted Oracle validation or
`make agent-quality` for interactive, potentially billable real-model samples.
The 40-case mode allows 1–3 repetitions per case and retains exact report
profiles and historical two-case report compatibility. Use
`make agent-quality-probe` or `python3 scripts/run-agent-baseline.py probe <report.json>`
to perform **only** a strict Schema + up to two synthetic Tool/replay preflight
requests before paying for full task sampling. The separate
`make agent-quality-pilot` / `python3 scripts/run-agent-baseline.py pilot <report.json>`
performs that preflight and then **at most one** real evidence task, `code-01`,
using the original 40-case manifest and Oracle. Pilot results are explicitly
partial and ineligible for numerical full-suite comparisons. A successful probe produces a
`preflight_only_passed` report with **zero attempted tasks**, not a quality
score; it cannot be numerically compared with full runs, and `retry` refuses
probe-only reports to prevent accidentally launching all 40 tasks.

Requirements: the repository's Go toolchain, Git, Python 3.9 or newer, and a
terminal that can hide password input. No Python packages need to be installed.
From the repository root:

```sh
python3 scripts/run-agent-baseline.py
# Equivalent interactive Make target:
make agent-baseline
```

To run again with a saved report's public configuration:

```sh
python3 scripts/run-agent-baseline.py retry artifacts/agent-baselines/previous-run.json
# Diagnose a failing provider with only one repeat per case (two task samples):
python3 scripts/run-agent-baseline.py retry artifacts/agent-baselines/previous-run.json --repetitions 1
```

`retry` validates the report and displays its exact endpoint, model, budgets,
repetitions and explicit unknown-model opt-in. It checks those settings against
the current runner, builds the current checkout, and asks only for a new hidden
API key. It starts a new measured run, including the normal native-schema probe;
it does not resume old samples or overwrite the original report. `--repetitions 1`
changes only the new run's sample count, preserving the old report and showing
the changed count in the new configuration. Saved endpoints
are not expanded or silently changed. To correct configuration, use the ordinary
interactive command instead. A successful probe proceeds to the requested task
samples; a failed probe still makes no task calls.

The script asks for the protocol, base URL or complete endpoint, exact
provider-native model ID, documented context capacity, task output budget,
repetitions, and an **optional reasoning effort**. The new `reasoningEffort`
field accepts `none` (OpenAI only), `low`, `medium`, `high`, `xhigh`,
or `max`; leaving it blank preserves the model's default. A configured
level must also be explicitly supported by the exact chosen model, or the
preflight stops **before sending HTTP**. The field is carried through schema
preflight, synthetic OpenAI Tool/replay probing, and the real two-case Agent
workload, including frozen Context and crash/lease recovery. It is recorded
as nonsecret public configuration in the report; historical reports without
this field remain valid and preserve their original meaning. An *explicit*
null/empty value or a case-folded alias such as `ReasoningEffort` is not
an omission and is rejected by the Go stdin boundary before preflight. The
Python launcher similarly rejects aliases while keeping historical reports
with extra non-execution metadata readable.

It builds the
current checkout before requesting the API key. Enter the key at the hidden
terminal prompt; do not paste it into a command, report or chat.

| Input | Meaning |
| --- | --- |
| Protocol | OpenAI **Responses** or Anthropic **Messages** |
| Endpoint | Base URL or complete API request URL; the final resolved URL is shown before key entry; blank selects the official default |
| Model | Exact provider-native model ID; do not add the runtime router's vendor prefix |
| Context tokens | The selected model's documented capacity; the script does not infer it from its name |
| Maximum output tokens | This task's per-request output budget; default 1,024, rather than the model's maximum supported output capacity |
| Repetitions | 1–20 repetitions of each of two cases; default 3, for six task samples |
| Unknown-model schema opt-in | Explicit permission to probe native strict JSON Schema for an unlisted model; default no |
| API key | Hidden input, passed to the already built runner through stdin |

**Capability source:** The SDK and its OpenAI/Anthropic adapters no longer
embed any public-model ID list. This baseline CLI is Host code: its existing
`allowUnknownStructuredModel` selection is an explicit Host declaration for
the exact chosen model, **not** a remote capability discovery or a guarantee
that the Provider will accept a strict schema. The real Schema/Tool replay
probes remain mandatory before task sampling. An explicit `reasoningEffort`
is a **user preference, not a proof of upstream support**: without an
independent Host-certified `EffortLevels` entry, it is rejected before any
physical HTTP. The baseline also requires a positively certified mandatory
Tool capability for its Tool/reasoning replay probe; merely selecting the
unknown-model Schema opt-in never authorizes forced Tools or effort.

To run the baseline with a verified model, the **Host operator** provisions
a trusted JSON file outside the SDK and exposes its path via
`GAOGE_MODEL_PROFILES_FILE` in the environment of the baseline runner.
The user-facing baseline JSON stdin cannot inject or override that path.
For example, Host-owned content (not shipped by the SDK):

```json
{
  "host-verified-model-id": {
    "StructuredJSONSchema": true,
    "EffortLevels": ["low", "medium", "high"],
    "SupportsForcedToolChoice": true,
    "SupportsSamplingWhenEffortOmitted": false
  }
}
```

The Host can instead directly supply a `model.ModelProfileSource` in its
Go integration. The file loader is bounded (256 KiB), rejects ambiguous
JSON keys/invalid fields and never logs its contents or path on failure.
The operator, not user messages or the SDK, authenticates the source and
keeps the selected model facts current. A changed selected model profile
invalidates old pending bindings; unrelated catalog updates do not.
See [provider adapter contract](provider-adapters.md).

The context capacity must leave at least 8,192 tokens after reserving the output
ceiling for the historical two-case baseline, whose Host service input ceiling
remains fixed at **8,192**. The separate `evidence-40-v1` workload now has a
**32,768** Host service limit to admit stateless encrypted reasoning replay under
the conservative serialized-byte hard estimate while still archiving the large
dossier. The effective input limit remains the minimum of the declared model
window minus reserved output and the Host service cap; it does not claim an
exact Provider tokenizer or override model capacity. These policies are included
in distinct measurement profiles and dataset hashes; old and new reports must
not be numerically compared.

Official endpoint defaults are `https://api.openai.com/v1/responses` and
`https://api.anthropic.com/v1/messages`. Interactive input resolves only the
following recognizable base URL forms, before reading a key or sending a request:

| Input form | OpenAI Responses | Anthropic Messages |
| --- | --- | --- |
| `https://gateway.example` or its root `/` | Append `/v1/responses` | Append `/v1/messages` |
| `https://gateway.example/v1` | Append `/responses` | Append `/messages` |
| `https://gateway.example/proxy/v1` | Preserve the prefix and append `/responses` | Preserve the prefix and append `/messages` |
| Complete endpoint or another custom path | Preserve the supplied path | Preserve the supplied path |

The launcher displays any expansion and the final URL before key entry. It does
not discover routes, probe alternatives, convert Chat Completions, or change an
endpoint belonging to the other protocol. HTTPS is required except for explicit
loopback HTTP used by local tests. URL credentials, query parameters and
fragments are rejected. Redirects remain disabled by the provider transport.

This convenience belongs only to interactive input. The SDK and the runner's
stdin contract still receive a complete request URL. Existing reports are read
with their original endpoint unchanged, including earlier runs that posted to
a gateway's root URL.

The native-schema probe now uses JSON-only instructions matching the supplied schema (`native-json-schema-v2`). The former request for a plain sentence conflicted with the API output constraint. The preflight version is part of the measurement profile and dataset fingerprint; historical reports remain unchanged. A pass still cannot distinguish native enforcement from a model choosing to follow the compatible prompt.

Every run first makes a small native strict-schema probe. An unknown model fails
before dispatch unless the user explicitly enables the exact-model override.
For OpenAI Responses, a passing Schema probe is followed by a separate,
side-effect-free stateless Tool/reasoning replay admission test (up to two SSE
model calls). The first SSE call requests exactly one synthetic
baseline_probe_echo Tool call, with store:false and
include:["reasoning.encrypted_content"]. It checks the returned Tool call and,
whenever reasoning occurs, requires the provider's encrypted reasoning item.
The second SSE call replays the original provider evidence and a matching local
synthetic Tool result, then requires a valid strict-schema final JSON answer.
The test never registers or executes real task tools or saves a draft.
Failure aborts before task sampling.

The new OpenAI preflight profile is
native-json-schema-v2-openai-tool-replay-v1, allowing up to three separately
bounded model calls. This changes the dataset fingerprint and prevents direct
numerical comparison with historical Schema-only profiles. The Schema probe's
usage remains in preflight.usage, while preflight.toolProbe records independent
model calls, HTTP calls, usage coverage, reasoningSeen, encryptedReplaySeen,
stage and safe failure diagnostics. A model that returns no reasoning can pass
tool round-tripping but this does not prove encrypted reasoning support.
Anthropic keeps its own native Schema admission and signed reasoning support;
it does not need OpenAI encrypted replay admission.

Passing these specific probes is useful endpoint/model compatibility evidence,
not proof of universal support. Failure does not silently drop reasoning,
weaken schema validation, enable remote storage or switch API protocols. Probe
usage and task sample usage/latency remain separate. Historical reports retain
their original measurement profiles.

## Compare reasoning effort without changing the workload

Run the interactive launcher with identical protocol, endpoint, exact model ID,
context capacity, output tokens, source revision and repetition count, changing
only the explicit reasoning effort. Reports are retained separately; compare
the two JSON files with `python3 scripts/run-agent-baseline.py compare
OLD.json NEW.json`. The comparison now prints `reasoningEffort` alongside
the other public settings; effort differences alone do not change the
Task/Dataset hash and do not invalidate numerical comparison. Historical
omitted-effort reports show the model default; do **not** interpret that
as a confirmed value such as `medium`.

Compare success rate, completed and skipped cases, p50/p95 duration, the
original Tool execution count, model calls, known tokens (including reasoning)
and missing usage coverage. Keep the strict-schema and OpenAI stateless
Tool/reasoning replay preflight results separate from task scores. A failed or
incomplete sample stays in the denominator, and unavailable usage stays
unknown, not zero. A two-task sample is a functional smoke baseline, not a
statistically reliable overall model/effort ranking. No price table is applied;
monetary cost requires your current provider billing rates.

Higher effort may need a larger per-call output budget because reasoning tokens
share the output ceiling. Changing that budget changes the measurement
profile and prevents direct numeric comparison to the old configuration.
Unsupported levels, gateway-proxy model aliases, and Providers without the
required physical response/replay evidence do not silently downgrade to a
different effort. No new HTTP credentials, provider capability registry,
Kernel state, or transcript Store is created.

## If a run reports failed

The console and Markdown summary explain the failing stage, the safe error code,
and how many task samples ran. A preflight failure with `attempted = 0` means
that the task cases never started; all requested cases remain skipped.

Preflight events may include an observed HTTP status and a fixed response kind
(`json`, `html`, `event_stream`, or `other`). Raw HTTP headers are not recorded.
A response that was never received has no invented status. Earlier reports
without these fields remain readable.

### See the actual failed response

A failed preflight now includes `responseDebug` by default. The console displays
the captured HTTP response body and the SDK's extracted answer directly; JSON
and Markdown reports preserve the same redacted text. The normal run and
`retry <report.json>` commands need no additional debug flag. Successful
preflights omit this failure-only field.

The observer retains at most 256 KiB of the bytes consumed by the adapter. After
credential redaction, the displayed body is bounded to 256 KiB and the extracted
answer to 64 KiB. `capturedBytes` counts the retained original byte prefix, not
the total response size. `capture` distinguishes complete, unavailable,
incomplete, read-error and over-limit observations; `bodyTruncated` and
`answerTruncated` explicitly identify shortened output. An incomplete body is
shown as the observed prefix, not hidden or presented as a complete response.

The current API key and recognized credential fields are redacted before the Go
event is emitted; `redacted` records replacement. JSON may be reserialized when
redaction is needed. Console control characters are escaped, the extracted
answer has a visible JSON-string representation, and Markdown uses a safe code
fence. These display transformations never alter the answer used by the original
JSON/schema validator. The observer adds no request, retry or body drain.

Historical reports that did not save a body cannot recover it later. They remain
readable and unchanged; a new run is required to collect missing response text.

A failed OpenAI Tool/replay probe reports its error separately in
preflight.toolProbe, including its own HTTP status and bounded redacted SSE body
(responseDebug). The top-level preflight HTTP status continues to refer only
to the earlier JSON Schema probe. Encrypted reasoning is never printed or
saved; reasoningSeen and encryptedReplaySeen are boolean observations.
Console and Markdown identify which gate failed, how many preflight calls
were attempted, and how many task samples were skipped.

Task failures also display and save `lastResponseDebug`: the final HTTP body
actually consumed by the adapter in that sample, the physical request count and
last observed HTTP status/type. The observer does not make extra calls. A
response seen before a later local validation failure is **not** automatically
the cause of that failure; inspect the recorded physical/model call counts.
`provider_replay_unavailable` is distinct from generic `provider_unsupported`:
stateless OpenAI reasoning-plus-function continuation requires the provider's
opaque encrypted reasoning item. Its `encrypted_content` payload is suppressed
in the saved debug body while its presence or absence remains observable.
Never bypass replay validation, authorization or the exactly-once-effect guard
to make the model pass. Reports may still contain other response-generated
content, so review them before sharing.

A `strict_schema_probe_failed` event can additionally include `schemaCheck`.
This records only fixed JSON-type labels, booleans and counts: whether content
and valid JSON exist, whether the original validator accepted the fixed schema,
the presence/type of the required `ok` field, whether a boolean `ok` is true,
the count of extra properties, and unexpected Tool/artifact/continuation facts.
Object-field facts are omitted for non-object output. It does not include output
text, property names, arbitrary values, validation errors or fingerprints.
Earlier reports without `schemaCheck` remain valid. The original strict schema
still decides success; diagnostics do not extract JSON, repair a response or
retry with a weaker contract.

### Diagnose native-schema failures

An OpenAI `strict_schema_probe_failed` event can also include `wireCheck` from
that same preflight request. It observes the actual adapter HTTP boundary:

- A separate `GetBody` copy checks the outbound `text.format` type, explicit
  strict setting and semantic equality with the fixed probe schema.
- A bounded response-body observer records the original message order, phase,
  text/refusal/other part counts, per-message JSON/schema validity and equality
  with the adapter's final content. Part-validity counts are explanatory only;
  a valid JSON document can span multiple text parts.
- The optional response `text.format` echo is classified separately. A missing
  echo is not evidence that native schema is unsupported.

The observer captures at most 256 KiB per body in memory and emits at most 16
message summaries. `wireCheck` itself contains no response text, arbitrary
property names, values, IDs, headers, hashes or raw errors; failed preflights
expose redacted body text separately in `responseDebug`. Observation adds no
request or retry and preserves the original body read, close and error behavior.
Incomplete, oversized or unavailable wire captures remain explicitly marked;
they do not become negative capability findings. The normal validator remains
the authority for passing or failing the probe.

| Complete observation | Supported conclusion |
| --- | --- |
| Outbound format/strict/schema does not match the probe | The contract is already wrong at the local HTTP boundary |
| Correct outbound contract; the unique final or sole legacy message is invalid on the wire and exactly matches the adapter content | The received upstream answer violated the requested contract; text assembly did not introduce this failure |
| The unique original final satisfies the schema, but the adapter's final content differs and fails | Investigate the local response projection |
| Multiple messages without phase, an unsupported layout or an incomplete capture | The evidence is ambiguous; do not select whichever text happens to parse |

Even a confirmed upstream violation does not distinguish a gateway forwarding
problem from a routed model's behavior. The HTTP JSON envelope and the JSON
inside its answer are separate contracts. Failure of this deliberately strong
native-schema probe does not establish the Agent's task-solving quality: no task
sample has run. Changing the prompt to coax JSON or stripping code fences would
not validate the original native contract.

Use the observations to choose the next check:

| Observation | Next check |
| --- | --- |
| Root/base URL in an earlier report | Run the updated launcher and inspect the resolved API endpoint before entering the key |
| HTTP 200 with HTML | Verify that the configured address reaches the API rather than a website or gateway page |
| HTTP 200 with JSON and `strict_schema_probe_failed` | The adapter returned a model response, but its projected final output failed the probe; use `schemaCheck` to distinguish invalid JSON, wrong shape/value, extra properties, or unexpected continuation |
| `schemaCheck.jsonValid = false` | Inspect the provider/adapter's final-answer handling and native strict-schema behavior; a JSON HTTP envelope does not imply that the contained answer is valid JSON |
| `schemaCheck.schemaValid = true` with a failed probe | Inspect the reported Tool/artifact counts and continuation flag; the probe also requires a terminal, tool-free answer |
| HTTP 401 or 403 | Check the key, its permissions, and gateway access policy; the status alone does not establish which one is wrong |
| HTTP 404 | Check the complete endpoint and model identifier |
| HTTP 400 or 422 | Check the API protocol, model, native schema support and task output budget |
| HTTP 3xx | Configure the final API URL directly; the client does not forward credentials through redirects |
| `model.upstream_timeout`, no HTTP status | A typed transport timeout occurred before an HTTP response was observed; check network, proxy and endpoint reachability before another live sample. This code alone does not identify DNS, TCP, TLS or waiting-for-response as the failing phase |
| No HTTP status with a generic failure | Check connectivity, timeout and provider availability; do not infer a server status or a particular network phase from a generic error |

The probe's 60-second Context deadline is separate from the HTTP transport's
connection and TLS deadlines. A lower transport deadline may fire first. A
network timeout without an observed HTTP response provides no new evidence
about native-schema support, credentials, model output quality or the task
oracle. Reducing output tokens or sample repetitions does not repair connection
establishment. Historical failures retain their original classification; the
launcher does not infer a new cause from duration alone.

The OpenAI adapter distinguishes `commentary` from `final_answer` in phased
Responses output and preserves original phases on continuation. Its previous
text concatenation could make a valid final JSON answer fail this probe.
Offline fixtures reproduce and cover that defect, including the task's Context
and recovery path. A historical failed report without the original response
cannot establish whether that defect occurred in that particular live request.
Do not infer gateway behavior or a model's general capability from the failure
code alone. See the [adapter upgrade note](releases/archive/unreleased-openai-response-phases.md).

For this small task, start with the default 1,024 output-token budget rather than
copying the model's maximum supported output capacity. Keep the same task output
budget when comparing model reports. After correcting a configuration issue, run
again to produce a new observation; keep the earlier failure reports intact.

## Compatibility verdicts and recheck policy

A baseline report is a **dated observation** for its exact provider, complete
endpoint, model ID, request protocol, measurement profile, and source revision.
Use only capabilities actually exercised. HTTP reachability, native JSON Schema
compliance, SSE Function-call generation, encrypted reasoning replay,
two-turn Tool continuation, and successful Agent task/recovery are separate
claims. A passed JSON Schema preflight alone must not be described as a
successful Agent run.

When an OpenAI tool-bearing Responses request specifies store:false and
include:["reasoning.encrypted_content"], returns reasoning plus a Function
call, but the complete upstream response lacks encrypted_content, classify
that observation as provider_replay_unavailable. The adapter must fail closed
before performing the Tool action. Preserve the bounded, locally redacted
evidence and the exact HTTP-request count. Do not infer which gateway hop
caused the loss or mark the underlying model globally unsupported.

A known incompatibility is not a timeless SDK blacklist, a permanent failure
registry, or an instruction to retry automatically. Continue unrelated offline
and deterministic governance tests; pause billable live samples for that exact
endpoint/model until the upstream provider reports a change or the host
chooses another route. If a new check is explicitly authorized, create a
fresh report using the one-repetition option. Keep old reports intact and do
not compare numeric task scores across different admission profiles or
repetition counts.

Endpoint-specific observations belong in local, ignored
artifacts/agent-baselines/ files rather than hardcoded SDK provider rules.
Never paste raw SSE response bodies, encrypted replay payloads, or API keys
into tracked documentation, issue reports, or pull requests without separate
review.

## What is held constant

Each sample gets fresh in-memory Kernel/Harness stores and model instances. The
two fixed cases are data variants of one release-evidence workflow:

| Case | Expected deployment code | Expected deployment window |
| --- | --- | --- |
| `release-lime` | `LIME-42` | Wednesday 03:00–03:30 UTC |
| `release-violet` | `VIOLET-83` | Friday 09:15–09:45 UTC |

The model must fetch the synthetic dossier, recover a fact from a deep Context
artifact, save one local draft, and return the required structured fields.
The task instructions suggest a 128-character artifact query page so that the
returned evidence fits alongside both providers' native transcript overhead.
This is a prompt instruction, not a new SDK reader limit; the oracle checks the
actual recovered evidence. The historical two-case service ceiling stays fixed at 8,192 tokens; the
40-case evidence suite uses its separately identified 32,768-token ceiling.
After the draft's Tool receipt commits, a controlled interruption reconstructs
the runners. The same Run and Turn must complete without executing the committed
Tool call again. The oracle checks source facts, archived evidence, actual
retrieval, the saved draft, output bounds and recovery identity.

This is one task family, not two unrelated capability benchmarks. The draft is
an in-memory fixture; the task does not deploy a release or send a message.

## Reports and comparison

The phase-support revision raises the baseline's service input ceiling from
6,144 to 8,192. A full native phase/replay fixture measured a conservative hard
estimate of 6,758 before the final recovery dispatch; the former ceiling could
not accommodate that supported transcript. This is an example policy change,
not a new SDK default or a weaker estimate. The roughly 120 KB dossier still
requires archival and actual retrieval, and all task, native-schema and recovery
checks remain in force. The larger ceiling is included in the saved measurement
profile and its dataset hash. Older reports remain readable with their recorded
budgets, but the comparison command rejects old/new profile score comparisons.

Reports are written under the ignored `artifacts/agent-baselines/` directory as
a unique JSON file and a Markdown summary. The script prints their exact paths.
The launcher checkpoints each completed sample as it receives that event.
Cancellation, a malformed runner event or an early runner exit preserves the
observations already collected and marks the run incomplete or interrupted.

The report includes:

- Source revision and working-tree dirty status, task version, dataset hash and
  measurement profile.
- Protocol, endpoint, model and explicit budgets.
- Every attempted sample, its stage, outcome and bounded failure code.
- Oracle and recovery observations, model/Tool call counts and real elapsed time.
- Provider-reported input/output usage and coverage; missing usage is unknown,
  not zero consumption.
- Requested, attempted, passed, failed and skipped sample counts, plus timing
  statistics with their sample count.

End-to-end duration includes model calls, local Tools, Context preparation and
recovery orchestration. The fault-test Store clock deliberately advances for
lease expiry; performance measurement uses the real monotonic clock instead.
Cache/reasoning counters are usage detail, not extra tokens to add again to
input plus output. No price or monetary cost is inferred.

Read a sample's checks together with its `stage`. A false oracle or recovery
check after an early failure can mean that the check was not reached; it is not
by itself evidence of a wrong answer or duplicate runtime execution. The report
separates a repeated committed call from a new Tool call chosen by the model
after recovery.

Failures are retained. Do not repeatedly run a model until it passes and discard
earlier failures when building the reference dataset. A report is an observation;
creating it does not automatically approve or replace a reference baseline.

Run another model with the same workload and output ceiling, then compare the
two exact JSON files printed by the script:

```sh
python3 scripts/run-agent-baseline.py compare \
  artifacts/agent-baselines/BASELINE.json \
  artifacts/agent-baselines/CANDIDATE.json
```

Comparison is offline and never requests a key. It requires compatible task,
dataset and measurement profiles; it refuses to merge incompatible results into
a numerical performance claim. Provider, model, endpoint and source revision may
differ and are shown explicitly. Different context capacities are called out.
Incomplete runs cannot establish an overall improvement. Small sample counts
remain visible: a few runs can establish this configuration's initial baseline,
not a universal model ranking.

## Credentials and output boundary

The API key is never a command-line argument, environment fallback, temporary
configuration file or report field. The launcher removes inherited OpenAI and
Anthropic key environment variables before starting build/runner subprocesses.
The runner receives one bounded stdin JSON object; public configuration and
credential-bearing input use separate representations.

Reports exclude model request bodies and authorization headers. Failed
preflights now retain bounded, redacted HTTP response content and the extracted
answer, including provider error-message content when received; these are local
debug artifacts, so review their contents before sharing them. Transport error
categories remain stable and bounded rather than copying raw network errors.
The launcher also redacts the entered key from persisted strings and visible
diagnostics. If terminal echo cannot be disabled, key entry fails
instead of falling back to visible input. Python strings are not guaranteed to
be securely erased from memory; this workflow makes no such claim.

## Evidence boundaries and offline checks

```sh
make agent-baseline-test
go test ./go/agent-runtime-harness/examples/task-agent -count=1
make check
```

These checks use synthetic keys and local HTTP fixtures. They do not call real
model services. Protocol fixtures exercise the actual OpenAI/Anthropic adapters,
including streaming, strict schema, endpoint and authentication wiring. Launcher
tests cover credential transport, partial reports and comparison gates.

Keep the following evidence distinct:

| Evidence | What it establishes |
| --- | --- |
| Scripted task and local HTTP tests | Reproducible execution and protocol wiring |
| User-run model baseline | Observed model behavior on this task and configuration |
| PostgreSQL child-process recovery integration | Durable recovery across the tested real process-loss boundary |

The live task still uses shared memory stores and reconstructs runners in one
process, with a controllable Store clock. It does not prove survival of actual
memory-store process loss. It interrupts after a known committed Tool receipt;
unknown external effects still require reconciliation rather than blind replay.
See the [Agent task guide](agent-task-workflow.md) for durable-store integration.
