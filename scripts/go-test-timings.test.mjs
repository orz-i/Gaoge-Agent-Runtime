import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import test from "node:test";
import { goTestResults, runGoTests, validateExecutedTests } from "./go-test-timings.mjs";
import { timingSummary } from "./ci-timings.mjs";

const pkg = "example.com/task-agent";
const expected = [{ package: pkg, test: "TestLifecycle" }];
const event = (Action, Test, Elapsed, extra = {}) => ({ Action, Package: pkg,
  Time: "2026-11-30T00:00:00Z", ...(Test ? { Test } : {}), ...(Elapsed === undefined ? {} : { Elapsed }), ...extra });
const success = () => [event("run", "TestLifecycle"), event("run", "TestLifecycle/recovery"),
  event("pass", "TestLifecycle/recovery", 0.5), event("pass", "TestLifecycle", 1.25), event("pass", null, 1.3)];
const spawnResult = (events, extra = {}) => ({ status: 0, signal: null,
  stdout: events.map((row) => JSON.stringify(row)).join("\n") + "\n", ...extra });
const sink = () => ({ text: "", write(value) { this.text += value; } });

function fixture(t) {
  const directory = mkdtempSync(path.join(tmpdir(), "go-test-timings-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  return { directory, env: { CI_TIMING_DIRECTORY: directory, GITHUB_JOB: "race" },
    records: () => readFileSync(path.join(directory, "race-go-tests.jsonl"), "utf8").trim().split("\n").map(JSON.parse) };
}

test("Go event timing retains top-level and subtest durations separately and marks unfinished tests", () => {
  const rows = goTestResults([...success(), event("run", "TestInterrupted"),
    event("output", "TestInterrupted", undefined, { Time: "2026-11-30T00:00:05Z", Output: "sensitive content" })]);
  assert.deepEqual(rows.map(({ test, result, durationMs }) => ({ test, result, durationMs })), [
    { test: "TestLifecycle/recovery", result: "pass", durationMs: 500 },
    { test: "TestLifecycle", result: "pass", durationMs: 1250 },
    { test: "TestInterrupted", result: "incomplete", durationMs: 5000 },
  ]);
  assert.doesNotMatch(JSON.stringify(rows), /sensitive content/u);
  assert.throws(() => goTestResults([event("pass", "TestBad", -1)]), /elapsed/u);
});

test("execution verification rejects no-op, missing, extra, repeated, skipped, failed, or unfinished top-level tests", () => {
  validateExecutedTests(success(), expected);
  // Child skips do not omit a top-level test and remain visible in timing data.
  validateExecutedTests(success().map((row) => row.Test?.includes("/") && row.Action === "pass" ? { ...row, Action: "skip" } : row), expected);
  for (const events of [[], success().filter((row) => row.Action !== "run"),
    success().filter((row) => row.Test !== "TestLifecycle" || row.Action !== "pass"),
    [...success(), event("run", "TestUnexpected"), event("pass", "TestUnexpected", 0)],
    [...success(), event("run", "TestLifecycle")], [...success(), event("pass", "TestLifecycle", 0)],
    success().map((row) => row.Test === "TestLifecycle" && row.Action === "pass" ? { ...row, Action: "skip" } : row),
    success().map((row) => row.Test === "TestLifecycle" && row.Action === "pass" ? { ...row, Action: "fail" } : row),
    success().map((row) => ({ ...row, Package: "example.com/wrong" })),
  ]) assert.throws(() => validateExecutedTests(events, expected), /complete shard/u);
  assert.throws(() => validateExecutedTests(success().filter((row) => row.Test), expected), /package did not pass/u);
  for (const wanted of [[], [...expected, ...expected]]) {
    assert.throws(() => validateExecutedTests(success(), wanted), /nonempty and distinct/u);
  }
});

test("timing-disabled runs preserve Go arguments and inherited output", () => {
  const args = ["test", "-race", "./...", "-count=1"];
  let called = false;
  runGoTests(args, "/fixture", { env: {}, spawn(command, actual, options) {
    called = true;
    assert.equal(command, "go");
    assert.deepEqual(actual, args);
    assert.equal(options.cwd, "/fixture");
    assert.equal(options.stdio, "inherit");
    assert.equal(options.shell, false);
    return { status: 0 };
  } });
  assert.ok(called);
});

test("JSON runs echo Go output and publish only test metadata for race and coverage", (t) => {
  const { directory, env, records } = fixture(t);
  const output = sink();
  for (const flags of [["-race"], ["-covermode=atomic", "-coverprofile=profile.out"]]) {
    runGoTests(["test", "./...", "-count=1", ...flags], "/fixture", { env, output, spawn(command, args, options) {
      assert.equal(command, "go");
      assert.equal(args.at(-1), "-json");
      assert.equal(options.stdio[1], "pipe");
      return spawnResult([...success(), event("output", null, undefined, { Output: "private Provider content\n" })]);
    } });
  }
  assert.equal(output.text, "private Provider content\nprivate Provider content\n");
  assert.deepEqual(records().map(({ kind, mode, durationMs }) => ({ kind, mode, durationMs })), [
    { kind: "go-subtest", mode: "race", durationMs: 500 }, { kind: "go-test", mode: "race", durationMs: 1250 },
    { kind: "go-subtest", mode: "coverage", durationMs: 500 }, { kind: "go-test", mode: "coverage", durationMs: 1250 },
  ]);
  assert.doesNotMatch(JSON.stringify(records()), /private Provider|profile.out|Output/u);
  const summary = timingSummary(directory);
  assert.match(summary, /Nested target\/module\/test\/subtest times overlap/u);
  assert.match(summary, /Go top-level tests/u);
  assert.match(summary, /Go subtests/u);
});

test("shard execution requires complete JSON evidence even with timing disabled", () => {
  runGoTests(["test", "-json"], "/fixture", { env: {}, expectedTests: expected, output: sink(), spawn(command, args) {
    assert.equal(args.filter((arg) => arg === "-json").length, 1);
    return spawnResult(success());
  } });
  assert.throws(() => runGoTests(["test"], "/fixture", { env: {}, expectedTests: expected, output: sink(),
    spawn: () => spawnResult([]) }), /complete shard/u);
  assert.throws(() => runGoTests(["test"], "/fixture", { env: {}, expectedTests: expected, output: sink(),
    spawn: () => ({ status: 0, stdout: "not JSON\n" }) }), /invalid Go test JSON/u);
});

test("test launch, timeout, and race failures retain their exit status and partial timing", (t) => {
  const { env, records } = fixture(t);
  for (const result of [{ status: 9 }, { status: null, signal: "SIGTERM" }, { status: null, error: new Error("spawn failed") }]) {
    assert.throws(() => runGoTests(["test", "-race"], "/fixture", { env, output: sink(),
      spawn: () => spawnResult([event("run", "TestInterrupted"), event("output", null, undefined,
        { Time: "2026-11-30T00:00:05Z" })], result) }),
    (error) => error.exitCode === (result.status ?? 1) && error.signal === (result.signal ?? null));
  }
  assert.equal(records().length, 3);
  assert.ok(records().every((row) => row.result === "incomplete" && row.durationMs === 5000));
});

test("timing storage and malformed advisory events cannot replace the original test outcome", (t) => {
  const { directory, env } = fixture(t);
  const file = path.join(directory, "not-a-directory");
  writeFileSync(file, "fixture");
  const options = { env: { ...env, CI_TIMING_DIRECTORY: file }, output: sink(), spawn: () => spawnResult(success()) };
  runGoTests(["test"], "/fixture", options);
  assert.throws(() => runGoTests(["test"], "/fixture", { ...options, spawn: () => spawnResult(success(), { status: 7 }) }),
    (error) => error.exitCode === 7);
  runGoTests(["test"], "/fixture", { ...options, spawn: () => ({ status: 0, stdout: "invalid JSON\n" }) });
});
