import assert from "node:assert/strict";
import test from "node:test";
import {
  discoverTaskAgentRaceTests, parseTaskAgentRaceInventory, partitionTaskAgentRaceTests,
  taskAgentFullRaceOnlyTests, taskAgentPackage, taskAgentRaceRuns, taskAgentRaceSeeds, validateTaskAgentRaceShards,
} from "./go-task-agent-shards.mjs";

const pkg = "example.com/task-agent";
const seeds = Object.values(taskAgentRaceSeeds).map((name) => ({ package: pkg, test: name }));
const inventory = [
  ...seeds,
  ...Array.from({ length: 31 }, (_, index) => ({ package: `${pkg}/extra`, test: `TestExtra${index}` })),
  { package: pkg, test: "ExampleTask" }, { package: pkg, test: "FuzzTask" },
];
const key = (entry) => JSON.stringify(entry);
const output = (entries) => entries.map((entry) => JSON.stringify({
  Action: "output", Package: entry.package, Output: `${entry.test}\n`,
})).join("\n");

test("compiled inventory reads every package's Test, Example, and Fuzz identities and excludes benchmarks", () => {
  const events = `${JSON.stringify({ Action: "start", Package: pkg })}\n${output([...inventory,
    { package: pkg, test: "BenchmarkExcluded" }])}\n${JSON.stringify({ Action: "output", Package: pkg, Output: "ok  example.com/task-agent  0.001s\n" })}`;
  assert.deepEqual(parseTaskAgentRaceInventory(events).map(key).sort(), inventory.map(key).sort());
  assert.deepEqual(parseTaskAgentRaceInventory([
    { Action: "output", Package: pkg, Output: "TestPar" },
    { Action: "output", Package: pkg, Output: "tial\nExampleTask\n" },
  ].map(JSON.stringify).join("\n")), [
    { package: pkg, test: "ExampleTask" }, { package: pkg, test: "TestPartial" },
  ]);
});

test("compiled inventory fails closed for malformed, failed, duplicate, child, or empty listings", () => {
  for (const text of [
    "not-json", "null", "{}", "", output([{ package: pkg, test: "BenchmarkOnly" }]),
    output([inventory[0], inventory[0]]), output([{ package: pkg, test: "TestParent/child" }]),
    JSON.stringify({ Action: "output", Output: "TestMissingPackage\n" }),
    `${output(inventory)}\n${JSON.stringify({ Action: "fail", Package: pkg })}`,
  ]) assert.throws(() => parseTaskAgentRaceInventory(text));
});

test("race discovery inherits the caller's environment and build tags and propagates process failures", () => {
  const env = { GOFLAGS: "-tags=fixture", CGO_ENABLED: "1", GOWORK: "fixture/go.work" };
  const spawn = (command, args, options) => {
    assert.equal(command, "go");
    assert.deepEqual(args, ["test", "-race", "-list", ".", "-json", "./..."]);
    assert.equal(options.cwd, "fixture");
    assert.equal(options.env, env);
    assert.equal(options.shell, false);
    return { status: 0, stdout: output(inventory) };
  };
  assert.equal(discoverTaskAgentRaceTests("fixture", { env, spawn }).length, inventory.length);
  for (const result of [{ status: 9 }, { status: null, signal: "SIGTERM" }, { status: null, error: new Error("launch") }]) {
    assert.throws(() => discoverTaskAgentRaceTests("fixture", { spawn: () => result }), /inventory failed/u);
  }
  discoverTaskAgentRaceTests("fixture", { spawn: (_command, _args, options) => {
    assert.equal(options.env, process.env);
    return { status: 0, stdout: output(inventory) };
  } });
});

test("race shards deterministically partition the full inventory with all four heavy seeds in separate buckets", () => {
  const groups = partitionTaskAgentRaceTests(inventory);
  assert.deepEqual(groups, partitionTaskAgentRaceTests([...inventory].reverse()));
  assert.deepEqual(groups, partitionTaskAgentRaceTests([...inventory.slice(9), ...inventory.slice(0, 9)]));
  validateTaskAgentRaceShards(inventory, groups);
  assert.deepEqual(Object.values(groups).flat().map(key).sort(), inventory.map(key).sort());
  for (const [label, seed] of Object.entries(taskAgentRaceSeeds)) assert.ok(groups[label].some((entry) => entry.test === seed));
  for (const entry of inventory) {
    assert.equal(Object.values(groups).filter((entries) => entries.some((candidate) => key(candidate) === key(entry))).length, 1);
  }
});

const reviewed = taskAgentFullRaceOnlyTests.map((test) => ({ package: taskAgentPackage, test }));

test("full race executes the four report consumers in one test binary, separate from candidate navigation", () => {
  const groups = partitionTaskAgentRaceTests(reviewed);
  const consumers = ["TestAcceptanceCommandRunsDistinctArtifactOracles", "TestAcceptanceReportRejectsPlannedProcessedAndOutcomeTampering",
    "TestAcceptanceStartedFailureCanStopBeforeArtifactOracle", "TestAcceptanceStopsAfterFirstFailedOutcomeAndKeepsOriginalDenominator"];
  const reports = Object.values(groups).find((entries) => consumers.every((name) => entries.some((entry) => entry.test === name)));
  assert.ok(reports);
  assert.ok(!reports.some((entry) => entry.test === "TestQualityCandidatesRecoverAllDistractorsViaRealAgentAndRecovery"));
});

test("partition validation rejects missing seeds, unknown, duplicate, missing, and empty assignments", () => {
  for (const seed of seeds) {
    assert.throws(() => partitionTaskAgentRaceTests(inventory.filter((entry) => key(entry) !== key(seed))), /seed/u);
  }
  for (const entries of [[], [...inventory, inventory[0]], [...inventory, { package: pkg, test: "TestParent/child" }]]) {
    assert.throws(() => partitionTaskAgentRaceTests(entries));
  }
  const labels = Object.keys(taskAgentRaceSeeds);
  for (const mutate of [
    (groups) => { groups.unexpected = []; },
    (groups) => { delete groups[labels[0]]; },
    (groups) => { groups[labels[0]] = []; },
    (groups) => { groups[labels[0]].push(groups[labels[0]][0]); },
    (groups) => { groups[labels[0]].push(groups[labels[1]][0]); },
    (groups) => { groups[labels[0]].push({ package: pkg, test: "TestUnknown" }); },
    (groups) => { groups[labels[0]].push({ package: "example.com/unknown", test: inventory[0].test }); },
    (groups) => { groups[labels[0]] = groups[labels[0]].filter((entry) => entry.test !== taskAgentRaceSeeds[labels[0]]); },
    (groups) => { groups[labels[0]] = groups[labels[0]].filter((entry) => entry.test === taskAgentRaceSeeds[labels[0]]); },
  ]) {
    const groups = structuredClone(partitionTaskAgentRaceTests(inventory));
    mutate(groups);
    assert.throws(() => validateTaskAgentRaceShards(inventory, groups));
  }
});

test("each package executes only anchored escaped top-level names, retaining all child tests", () => {
  const expanded = [...inventory, { package: `${pkg}/extra`, test: "TestRegex.+[x](a){2}?^$|\\" }];
  const allRuns = Object.keys(taskAgentRaceSeeds).flatMap((shard) => taskAgentRaceRuns(expanded, shard));
  assert.deepEqual(allRuns.flatMap(({ expectedTests }) => expectedTests).map(key).sort(), expanded.map(key).sort());
  for (const { args, expectedTests } of allRuns) {
    assert.deepEqual(args.slice(0, 2), ["test", "-race"]);
    assert.equal(args[2], expectedTests[0].package);
    assert.equal(args[3], "-count=1");
    const pattern = args[4].slice("-run=".length);
    assert.ok(pattern.startsWith("^(?:") && pattern.endsWith(")$"));
    assert.ok(!pattern.includes("/"));
    const selected = new RegExp(pattern);
    const packageInventory = expanded.filter((entry) => entry.package === args[2]);
    assert.deepEqual(packageInventory.filter((entry) => selected.test(entry.test)).map(key).sort(), expectedTests.map(key).sort());
    for (const { test: name } of expectedTests) {
      assert.ok(!selected.test(`${name}Extra`));
      assert.ok(!selected.test(`Prefix${name}`));
    }
  }
  assert.throws(() => taskAgentRaceRuns(inventory, "task-agent"), /unknown/u);
});

test("focused race defers exactly 12 package-qualified identities, retaining new tests and namesakes", () => {
  assert.equal(reviewed.length, 12);
  const keep = [...inventory, { package: taskAgentPackage, test: "TestNewRegression" },
    { package: taskAgentPackage, test: `${reviewed[0].test}Extended` }, { package: `${taskAgentPackage}/child`, test: reviewed[0].test }];
  const all = [...reviewed, ...keep];
  const runs = taskAgentRaceRuns(all, "task-agent-focused");
  assert.deepEqual(runs, taskAgentRaceRuns([...all].reverse(), "task-agent-focused"));
  assert.deepEqual(runs.flatMap(({ expectedTests }) => expectedTests).map(key).sort(), keep.map(key).sort());
  for (const { args, expectedTests } of runs) {
    const pattern = new RegExp(args[4].slice("-run=".length));
    assert.deepEqual(all.filter((entry) => entry.package === args[2] && pattern.test(entry.test)).map(key).sort(), expectedTests.map(key).sort());
  }
  const drift = all.slice(1);
  assert.deepEqual(taskAgentRaceRuns(drift, "task-agent-focused").flatMap(({ expectedTests }) => expectedTests).map(key).sort(), drift.map(key).sort());
  assert.throws(() => taskAgentRaceRuns(reviewed, "task-agent-focused"), /empty focused/u);
  assert.throws(() => taskAgentRaceRuns([...all, reviewed[0]], "task-agent-focused"), /duplicate/u);
});
