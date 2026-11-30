import { spawnSync } from "node:child_process";
import { appendFileSync, mkdirSync } from "node:fs";
import path from "node:path";

const identity = ({ package: pkg, test }) => JSON.stringify([pkg, test]);

// Keep Go's parent and child durations separate: parent timings include children.
// Store test identities and outcomes only; Output is echoed, never retained.
export function goTestResults(events) {
  const running = new Map();
  const results = [];
  let lastTime;
  for (const event of events) {
    if (event.Time) lastTime = event.Time;
    if (!event.Test || typeof event.Package !== "string") continue;
    const key = identity({ package: event.Package, test: event.Test });
    if (event.Action === "run") running.set(key, event.Time);
    if (!["pass", "fail", "skip"].includes(event.Action)) continue;
    if (!Number.isFinite(event.Elapsed) || event.Elapsed < 0) throw new Error("invalid Go test elapsed time");
    results.push({ package: event.Package, test: event.Test, result: event.Action,
      startedAt: running.get(key) ?? event.Time, durationMs: Math.round(event.Elapsed * 1000) });
    running.delete(key);
  }
  for (const [key, startedAt] of running) {
    const [pkg, test] = JSON.parse(key);
    results.push({ package: pkg, test, result: "incomplete", startedAt,
      durationMs: Math.max(0, Date.parse(lastTime) - Date.parse(startedAt)) || 0 });
  }
  return results;
}

export function validateExecutedTests(events, expected) {
  const expectedKeys = expected.map(identity);
  if (!expectedKeys.length || new Set(expectedKeys).size !== expectedKeys.length) {
    throw new Error("expected Go tests must be nonempty and distinct");
  }
  const starts = events.filter((event) => event.Test && !event.Test.includes("/") && event.Action === "run");
  const finishes = events.filter((event) => event.Test && !event.Test.includes("/") && ["pass", "fail", "skip"].includes(event.Action));
  const exact = (rows) => {
    const keys = rows.map((event) => identity({ package: event.Package, test: event.Test }));
    return keys.length === expectedKeys.length && new Set(keys).size === keys.length &&
      expectedKeys.every((key) => keys.includes(key));
  };
  if (!exact(starts) || !exact(finishes) || finishes.some((event) => event.Action !== "pass")) {
    throw new Error("executed Go tests must pass the complete shard exactly once (no missing, extra, duplicate, or skipped tests)");
  }
  const packages = new Set(expected.map((entry) => entry.package));
  if ([...packages].some((pkg) => !events.some((event) => event.Package === pkg && !event.Test && event.Action === "pass"))) {
    throw new Error("Go test shard package did not pass");
  }
}

function saveResults(events, mode, env) {
  if (!env.CI_TIMING_DIRECTORY) return;
  try {
    const job = env.GITHUB_JOB ?? "local";
    if (!/^[A-Za-z0-9_-]+$/u.test(job)) throw new Error("invalid timing job name");
    const records = goTestResults(events).map(({ package: pkg, test, result, startedAt, durationMs }) => ({
      schemaVersion: 1, job, kind: test.includes("/") ? "go-subtest" : "go-test", name: `${pkg}/${test}`,
      mode, startedAt, durationMs, result, exitCode: ["pass", "skip"].includes(result) ? 0 : 1, signal: null,
    }));
    if (!records.length) return;
    mkdirSync(env.CI_TIMING_DIRECTORY, { recursive: true });
    appendFileSync(path.join(env.CI_TIMING_DIRECTORY, `${job}-go-tests.jsonl`), records.map((record) => JSON.stringify(record)).join("\n") + "\n");
  } catch (error) {
    // Timing storage remains advisory, including when a test process times out.
    console.warn(`[ci-timing] unable to save Go test timing: ${error.message}`);
  }
}

export function runGoTests(args, cwd, { env = process.env, expectedTests, spawn = spawnSync, output = process.stdout } = {}) {
  const json = Boolean(env.CI_TIMING_DIRECTORY || expectedTests);
  const argv = json && !args.includes("-json") ? [...args, "-json"] : args;
  const result = spawn("go", argv, { cwd, env, encoding: "utf8", shell: false,
    stdio: json ? ["ignore", "pipe", "inherit"] : "inherit", maxBuffer: 100 * 1024 * 1024 });
  const events = [];
  let parseError;
  if (json) {
    for (const line of (result.stdout ?? "").split(/\r?\n/u).filter(Boolean)) {
      try {
        const event = JSON.parse(line);
        if (!event || typeof event !== "object" || typeof event.Action !== "string") throw new Error("invalid Go test event");
        events.push(event);
        if (typeof event.Output === "string") output.write(event.Output);
      } catch (error) {
        parseError ??= error;
        output.write(line + "\n");
      }
    }
    saveResults(events, args.includes("-race") ? "race" : args.some((arg) => arg.startsWith("-coverprofile=")) ? "coverage" : "test", env);
  }
  if (result.error || result.status !== 0) {
    const error = new Error(`go test failed (${result.signal ?? result.status ?? "launch error"})`);
    error.exitCode = result.status > 0 ? result.status : 1;
    error.signal = result.signal;
    throw error;
  }
  if (parseError && expectedTests) throw new Error("invalid Go test JSON output", { cause: parseError });
  if (parseError) console.warn("[ci-timing] unable to parse some Go test timing events");
  if (expectedTests) validateExecutedTests(events, expectedTests);
}
