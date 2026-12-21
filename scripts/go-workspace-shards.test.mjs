import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import test from "node:test";
import { allGoModules, allRootGroups, coverageProfileName, detachedModules, focusedRaceShards, modules, packageGroups, raceShards, runtimeModule, selectTargets, shards, validateLayout, workspaceGroups } from "./go-workspace-layout.mjs";
import { taskAgentFullRaceOnlyTests, taskAgentModule, taskAgentPackage, taskAgentRaceRuns, taskAgentRaceSeeds } from "./go-task-agent-shards.mjs";
import { mergeGoCoverage } from "./merge-go-coverage.mjs";
import { writeGoCoverageReport } from "./go-coverage-report.mjs";

const temporary = (t) => {
  const directory = realpathSync(mkdtempSync(path.join(tmpdir(), "go-shards-test-")));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  return directory;
};

test("each package discovered by the root module belongs to exactly one CI group", () => {
  const result = spawnSync("go", ["list", "-find", "-mod=readonly", "./..."], {
    cwd: new URL("../", import.meta.url), encoding: "utf8", env: { ...process.env, GOWORK: "off", GOFLAGS: "" },
  });
  assert.equal(result.status, 0, result.error?.message ?? result.stderr);
  const prefixes = allRootGroups.map((group) => `${runtimeModule}/${group}`);
  for (const pkg of result.stdout.trim().split(/\r?\n/u)) {
    const owners = prefixes.filter((prefix) => pkg === prefix || pkg.startsWith(`${prefix}/`));
    assert.equal(owners.length, 1, `expected one root CI group for ${pkg}`);
  }
});

test("six shards partition the public groups, private helpers and independent modules exactly once", () => {
  validateLayout();
  const work = readFileSync(new URL("../go.work", import.meta.url), "utf8");
  const listed = [...work.matchAll(/^\s+(\.|\.\/\S+)$/gmu)].map((match) => match[1] === "." ? "." : match[1].slice(2));
  assert.deepEqual(listed, [".", "go/agent-runtime-harness/examples/task-agent", "go/provider-transport"]);
  assert.doesNotMatch(work, /^\s*replace\b/mu);
  assert.deepEqual(modules, listed);
  assert.deepEqual(workspaceGroups, [...packageGroups, "go/internal", taskAgentModule, "go/provider-transport"]);
  assert.equal(packageGroups.length, 13);
  assert.equal(new Set(workspaceGroups.map(coverageProfileName)).size, 16);
  assert.deepEqual(Object.keys(shards), ["core", "sqlite", "harness-sqlite", "task-agent", "harness", "adapters"]);
  assert.deepEqual(detachedModules, ["integration/continuation-e2e", "integration/otel-e2e"]);
  assert.deepEqual(selectTargets("tidy-check", []).selected, [...modules, ...detachedModules]);
  assert.equal(new Set(allGoModules).size, 5);
  assert.throws(() => validateLayout({ ...shards, extra: [workspaceGroups[0]] }), /exactly once/u);
  assert.throws(() => validateLayout({ ...shards, sqlite: [] }), /exactly once/u);
  assert.throws(() => validateLayout({ ...shards, sqlite: ["go/unknown"] }), /exactly once/u);
  assert.deepEqual(shards.sqlite, ["go/agent-runtime-sqlite"]);
  assert.deepEqual(shards["harness-sqlite"], ["go/agent-runtime-harness-sqlite"]);
  assert.deepEqual(shards["task-agent"], ["go/agent-runtime-harness/examples/task-agent"]);
  assert.deepEqual(Object.keys(raceShards), ["core", "sqlite", "harness-sqlite", ...Object.keys(taskAgentRaceSeeds), "harness", "adapters"]);
  for (const [label, selected] of Object.entries(shards)) {
    if (label !== "task-agent") assert.deepEqual(raceShards[label], selected);
  }
  for (const label of Object.keys(taskAgentRaceSeeds)) assert.deepEqual(raceShards[label], [taskAgentModule]);
  validateLayout(focusedRaceShards);
  assert.deepEqual(focusedRaceShards["task-agent-focused"], [taskAgentModule]);
  assert.deepEqual(selectTargets("race", ["--shard=task-agent-focused"]), { selected: [taskAgentModule], shard: "task-agent-focused" });
  for (const mode of ["test", "race", "coverage"]) {
    assert.deepEqual(selectTargets(mode, []).selected, workspaceGroups);
    assert.equal(selectTargets(mode, []).shard, null);
    for (const [shard, selected] of Object.entries(mode === "race" ? raceShards : shards)) {
      assert.deepEqual(selectTargets(mode, [`--shard=${shard}`]), { selected, shard });
    }
  }
  for (const [mode, args] of [["lint", ["--shard=core"]], ["coverage", ["--shard=missing"]],
    ["race", ["--shard="]], ["race", ["--shard=core", "--shard=sqlite"]], ["test", ["--run=small"]],
    ["race", ["--shard=task-agent"]], ["coverage", ["--shard=task-agent-command"]],
    ["coverage", ["--shard=task-agent-focused"]], ["test", ["--shard=task-agent-focused"]],
    ["test", ["--shard=task-agent-command"]], ["race", ["--shard=task-agent-command", "--run=small"]]]) {
    assert.throws(() => selectTargets(mode, args), /known --shard/u);
  }
});

function coverageFixture(t) {
  const directory = temporary(t);
  const source = path.join(directory, "downloaded");
  const output = path.join(directory, "merged");
  for (const [shard, selected] of Object.entries(shards)) {
    const folder = path.join(source, `go-coverage-${shard}`);
    mkdirSync(folder, { recursive: true });
    writeFileSync(path.join(folder, "manifest.json"), JSON.stringify({ schemaVersion: 1, shard, commit: "fixture-sha", modules: selected }));
    for (const module of selected) writeFileSync(path.join(folder, coverageProfileName(module)), `mode: atomic\n${module}/source.go:1.1,2.1 1 1\n`);
  }
  const merge = (options = {}) => mergeGoCoverage(source, output, { commit: "fixture-sha", ...options });
  return { source, output, merge, core: path.join(source, "go-coverage-core"), sqlite: path.join(source, "go-coverage-sqlite") };
}

test("complete coverage uses the original statement union rather than averaging shard percentages", (t) => {
  const f = coverageFixture(t);
  const result = f.merge();
  assert.deepEqual(result, { coveredStatements: 16, totalStatements: 16, percent: 100, minimum: 70 });
  writeFileSync(path.join(f.sqlite, "agent-runtime-sqlite.out"), "mode: atomic\ngo/sqlite/a.go:1.1,2.1 10 1\ngo/sqlite/b.go:1.1,2.1 90 0\n");
  assert.throws(() => f.merge(), /below 70/u);
  const summary = JSON.parse(readFileSync(path.join(f.output, "summary.json"), "utf8"));
  assert.deepEqual(summary, { coveredStatements: 25, totalStatements: 115, percent: 21.74, minimum: 70 });
});

test("blocks repeated across shards are unioned and zero-execution statements remain in the denominator", (t) => {
  const f = coverageFixture(t);
  writeFileSync(path.join(f.core, "agent-runtime.out"), "mode: atomic\nshared.go:1.1,2.1 3 0\nzero.go:1.1,2.1 2 0\n");
  writeFileSync(path.join(f.sqlite, "agent-runtime-sqlite.out"), "mode: atomic\nshared.go:1.1,2.1 3 5\n");
  assert.deepEqual(f.merge(), { coveredStatements: 17, totalStatements: 19, percent: 89.47, minimum: 70 });
});

test("missing, extra, stale, wrongly assigned, or partial shards cannot pass the aggregate floor", (t) => {
  for (const mutate of [
    (f) => rmSync(f.sqlite, { recursive: true }),
    (f) => mkdirSync(path.join(f.source, "go-coverage-unexpected")),
    (f) => rmSync(path.join(f.core, "agent-runtime.out")),
    (f) => writeFileSync(path.join(f.core, "extra.out"), "mode: atomic\n"),
    (f) => writeFileSync(path.join(f.core, "manifest.json"), JSON.stringify({ schemaVersion: 1, shard: "core", commit: "older-sha", modules: shards.core })),
    (f) => writeFileSync(path.join(f.core, "manifest.json"), JSON.stringify({ schemaVersion: 1, shard: "core", commit: "fixture-sha", modules: [workspaceGroups[0]] })),
    (f) => writeFileSync(path.join(f.core, "agent-runtime.out"), "mode: count\na.go:1.1,2.1 1 1\n"),
    (f) => writeFileSync(path.join(f.core, "agent-runtime.out"), "mode: atomic\ninvalid\n"),
  ]) {
    const f = coverageFixture(t);
    mutate(f);
    assert.throws(() => f.merge());
  }
});

test("the unsharded and merged reporter retain the 70 percent floor and fail on invalid overrides", (t) => {
  const profiles = [{ name: "fixture", contents: "mode: atomic\na.go:1.1,2.1 7 1\nb.go:1.1,2.1 3 0\n" }];
  const directory = temporary(t);
  assert.equal(writeGoCoverageReport(profiles, directory).percent, 70);
  assert.throws(() => writeGoCoverageReport(profiles, directory, 71), /below 71/u);
  for (const value of ["not-a-number", -1, 101]) assert.throws(() => writeGoCoverageReport(profiles, directory, value), /invalid GO_COVERAGE_MIN/u);
});

test("the real workspace CLI runs complete test/race/atomic coverage argv and never writes a successful partial manifest", (t) => {
  const directory = temporary(t);
  const scripts = path.join(directory, "scripts");
  mkdirSync(scripts);
  for (const name of ["go-workspace.mjs", "go-workspace-layout.mjs", "go-coverage-report.mjs", "go-coverage-summary.mjs", "ci-timings.mjs", "go-test-timings.mjs", "go-task-agent-shards.mjs"]) {
    copyFileSync(new URL(`./${name}`, import.meta.url), path.join(scripts, name));
  }
  for (const module of allGoModules) {
    mkdirSync(path.join(directory, module), { recursive: true });
    writeFileSync(path.join(directory, module, "go.mod"), "module example.com/fixture\n");
    writeFileSync(path.join(directory, module, "go.sum"), "fixture hash\n");
  }
  const bin = path.join(directory, "bin");
  mkdirSync(bin);
  writeFileSync(path.join(bin, "go"), `#!/usr/bin/env node
const fs = require('node:fs');
const path = require('node:path');
const args = process.argv.slice(2);
const modfile = args.find(arg => arg.startsWith('-modfile='))?.slice('-modfile='.length);
const mod = modfile && fs.readFileSync(modfile, 'utf8');
const sum = modfile && fs.readFileSync(path.join(path.dirname(modfile), 'go.sum'), 'utf8');
fs.appendFileSync(process.env.CALLS, JSON.stringify({ cwd: process.cwd(), args, mod, sum, gowork: process.env.GOWORK, goflags: process.env.GOFLAGS }) + '\\n');
if (args.includes('./go/' + process.env.FAIL_MODULE + '/...')) process.exit(9);
if (args[0] === 'mod' && args[1] === 'tidy' && process.env.DRIFT_MODULE === path.basename(process.cwd())) {
  console.error('diff go.mod and go.sum');
  process.exit(1);
}
const profile = args.find(arg => arg.startsWith('-coverprofile='));
if (profile) fs.writeFileSync(profile.slice('-coverprofile='.length), 'mode: atomic\\nfixture/' + path.basename(profile, '.out') + '.go:1.1,2.1 1 1\\n');
if (args.includes('-json')) {
  let inventory = JSON.parse(process.env.INVENTORY);
  const emit = event => console.log(JSON.stringify(event));
  if (args.includes('-list')) {
    if (process.env.INVENTORY_MODE === 'failed') process.exit(7);
    if (process.env.INVENTORY_MODE === 'empty') inventory = [];
    if (process.env.INVENTORY_MODE === 'missing-seed') inventory.shift();
    if (process.env.INVENTORY_MODE === 'duplicate') inventory.push(inventory[0]);
    for (const entry of inventory) emit({ Action: 'output', Package: entry.package, Output: entry.test + '\\n' });
  } else {
    const pkg = args[2];
    const pattern = new RegExp(args.find(arg => arg.startsWith('-run=')).slice('-run='.length));
    let selected = inventory.filter(entry => entry.package === pkg && pattern.test(entry.test));
    if (process.env.EXECUTION_MODE === 'empty') selected = [];
    if (process.env.EXECUTION_MODE === 'missing') selected.pop();
    if (process.env.EXECUTION_MODE === 'duplicate') selected.push(selected[0]);
    if (process.env.EXECUTION_MODE === 'extra') selected.push({ package: pkg, test: 'TestUnexpected' });
    for (const entry of selected) {
      emit({ Action: 'run', Package: pkg, Test: entry.test });
      emit({ Action: 'run', Package: pkg, Test: entry.test + '/child/grandchild' });
      emit({ Action: 'pass', Package: pkg, Test: entry.test + '/child/grandchild', Elapsed: 0.01 });
      emit({ Action: process.env.EXECUTION_MODE === 'skipped' ? 'skip' : 'pass', Package: pkg, Test: entry.test, Elapsed: 0.02 });
    }
    if (process.env.EXECUTION_MODE !== 'no-package-pass') emit({ Action: 'pass', Package: pkg, Elapsed: 0.02 });
  }
}
`, { mode: 0o755 });
  if (process.platform === "win32") {
    // CreateProcess resolves go.exe, while Unix executes the fixture shebang.
    // Node receives "test" as its script path and forwards the remaining Go arguments.
    copyFileSync(process.execPath, path.join(bin, "go.exe"));
    for (const module of allGoModules) {
      for (const command of ["test", "mod"]) {
        writeFileSync(path.join(directory, module, command),
          `process.argv.splice(2, 0, ${JSON.stringify(command)}); require(${JSON.stringify(path.join(bin, "go"))});`);
      }
    }
  }
  const calls = path.join(directory, "calls");
  const inventory = [
    ...taskAgentFullRaceOnlyTests.map((name) => ({ package: taskAgentPackage, test: name })),
    ...Array.from({ length: 16 }, (_, index) => ({ package: "example.com/task-agent/extra", test: `TestExtra${index}` })),
    { package: "example.com/task-agent", test: "ExampleTask" }, { package: "example.com/task-agent", test: "FuzzTask" },
  ];
  const run = (mode, args = [], fail = "", drift = "", extraEnv = {}) => {
    writeFileSync(calls, "");
    return spawnSync(process.execPath, [path.join(scripts, "go-workspace.mjs"), mode, ...args], {
      encoding: "utf8", env: { ...process.env, PATH: `${bin}${path.delimiter}${process.env.PATH}`, CALLS: calls,
        FAIL_MODULE: fail, DRIFT_MODULE: drift, GOWORK: path.join(directory, "go.work"), GITHUB_SHA: "fixture-sha", GO_COVERAGE_MIN: "70", CI_TIMING_DIRECTORY: "",
        GOFLAGS: "-tags=fixture", INVENTORY: JSON.stringify(inventory), INVENTORY_MODE: "", EXECUTION_MODE: "", ...extraEnv },
    });
  };
  function assertCommands(mode, commands, selected) {
    assert.equal(commands.length, selected.length);
    for (const [index, { args, cwd }] of commands.entries()) {
      const group = selected[index];
      const separate = group === taskAgentModule || group === "go/provider-transport";
      const pattern = separate ? "./..." : `./${group}/...`;
      assert.equal(cwd, separate ? path.join(directory, group) : directory);
      const expected = ["test", ...(mode === "race" ? ["-race"] : []), pattern, "-count=1"];
      if (mode === "coverage") expected.push("-covermode=atomic", `-coverpkg=${pattern}`,
        `-coverprofile=${path.join(directory, "coverage/go", coverageProfileName(group))}`);
      assert.deepEqual(args, expected);
    }
  }
  for (const mode of ["test", "race", "coverage"]) {
    for (const [shard, selected] of Object.entries(mode === "race" ? { ...raceShards, ...focusedRaceShards } : shards)) {
      const result = run(mode, [`--shard=${shard}`]);
      assert.equal(result.status, 0, result.stderr);
      const commands = readFileSync(calls, "utf8").trim().split("\n").map(JSON.parse);
      if (mode === "race" && shard.startsWith("task-agent-")) {
        assert.ok(commands.every(({ cwd }) => cwd === path.join(directory, taskAgentModule)));
        assert.deepEqual(commands[0].args, ["test", "-race", "-list", ".", "-json", "./..."]);
        assert.deepEqual(commands.slice(1).map(({ args }) => args), taskAgentRaceRuns(inventory, shard).map(({ args }) => [...args, "-json"]));
        assert.ok(commands.every((command) => command.goflags === "-tags=fixture" && command.gowork === path.join(directory, "go.work")));
        continue;
      }
      assertCommands(mode, commands, selected);
      if (mode === "coverage") {
        const manifest = JSON.parse(readFileSync(path.join(directory, "coverage/go/manifest.json"), "utf8"));
        assert.deepEqual(manifest.modules, selected);
        assert.equal(manifest.commit, "fixture-sha");
        assert.ok(!existsSync(path.join(directory, "coverage/go/summary.json")));
      }
    }
  }
  for (const mode of ["test", "race", "coverage"]) {
    const result = run(mode);
    assert.equal(result.status, 0, result.stderr);
    const commands = readFileSync(calls, "utf8").trim().split("\n").map(JSON.parse);
    assertCommands(mode, commands, workspaceGroups);
  }
  for (const inventoryMode of ["failed", "empty", "missing-seed", "duplicate"]) {
    const result = run("race", ["--shard=task-agent-command"], "", "", { INVENTORY_MODE: inventoryMode });
    assert.equal(result.status, 1, result.stderr);
    assert.equal(readFileSync(calls, "utf8").trim().split("\n").length, 1, "invalid inventory must fail before execution");
  }
  for (const executionMode of ["empty", "missing", "duplicate", "extra", "skipped", "no-package-pass"]) {
    const result = run("race", ["--shard=task-agent-command"], "", "", { EXECUTION_MODE: executionMode });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /complete shard exactly once|package did not pass/u);
  }
  // Only the example gets an alternate manifest. Every tidy operation must
  // detect drift, use the standalone graph, and preserve the checked-in files.
  const tidy = run("tidy-check");
  assert.equal(tidy.status, 0, tidy.stderr);
  const tidyCommands = readFileSync(calls, "utf8").trim().split("\n").map(JSON.parse);
  assert.deepEqual(tidyCommands.map(({ cwd }) => cwd), allGoModules.map((module) => path.join(directory, module)));
  for (const [index, module] of allGoModules.entries()) {
    const { args, cwd, mod, sum, gowork } = tidyCommands[index];
    assert.equal(gowork, "off");
    if (module === taskAgentModule) {
      assert.deepEqual(args.slice(0, 3), ["mod", "tidy", "-diff"]);
      assert.equal(args.length, 4);
      assert.match(args[3], /^-modfile=/u);
      assert.equal(existsSync(args[3].slice("-modfile=".length)), false);
      assert.equal(mod, "module example.com/fixture\n\nreplace github.com/orz-i/Gaoge-Agent-Runtime => ../../../..\n");
      assert.equal(sum, "fixture hash\n");
    } else assert.deepEqual(args, ["mod", "tidy", "-diff"]);
    const result = run("tidy-check", [], "", path.basename(cwd));
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /diff go.mod and go.sum/u);
    assert.equal(readFileSync(path.join(directory, module, "go.mod"), "utf8"), "module example.com/fixture\n");
    assert.equal(readFileSync(path.join(directory, module, "go.sum"), "utf8"), "fixture hash\n");
  }
  assert.equal(run("coverage", ["--shard=core"], "agent-runtime").status, 1);
  assert.ok(!existsSync(path.join(directory, "coverage/go/manifest.json")));
  assert.equal(run("coverage").status, 0);
  assert.equal(JSON.parse(readFileSync(path.join(directory, "coverage/go/summary.json"), "utf8")).minimum, 70);
});

test("CI runs each full coverage/race shard, collects complete artifacts, and removes only redundant ordinary test invocations", () => {
  const read = (name) => readFileSync(new URL(`../${name}`, import.meta.url), "utf8");
  const ci = read(".github/workflows/ci.yml");
  const makefile = read("Makefile");
  const matrixes = [...ci.matchAll(/shard: \[([^\]]+)\]/gu)].map((match) => match[1].split(", "));
  assert.deepEqual(matrixes, [Object.keys(shards)]);
  assert.ok(ci.includes("shard: ${{ fromJSON(needs.race-plan.outputs.shards) }}"));
  assert.equal([...ci.matchAll(/fail-fast: false/gu)].length, 4);
  assert.match(ci, /coverage --shard=\$\{\{ matrix.shard \}\}/u);
  assert.match(ci, /race --shard=\$\{\{ matrix.shard \}\}/u);
  assert.match(ci, /cache-scope: race-\$\{\{ matrix.shard \}\}/u);
  assert.match(ci, /cache-scope: coverage-\$\{\{ matrix.shard \}\}/u);
  assert.match(ci, /name: go-coverage-\$\{\{ matrix.shard \}\}/u);
  assert.match(ci, /pattern: go-coverage-\*/u);
  assert.match(ci, /needs: \[coverage-go\]/u);
  assert.match(ci, /merge-go-coverage\.mjs coverage\/go-shards/u);
  assert.match(ci, /run-ci-targets\.mjs ts-coverage/u);
  assert.doesNotMatch(ci, /make ci-execution-no-race|make ci-coverage|GO_COVERAGE_MIN|--run=|continue-on-error: \$\{/u);
  assert.match(makefile, /ci-consumers:\n\tnode scripts\/run-ci-targets\.mjs \$\(filter-out go-test go-race ts-test ts-build,\$\(CHECK_EXECUTION_TARGETS\)\)/u);
  assert.match(read("ts/agent-runtime-client/package.json"), /"coverage": "vitest run --coverage"/u);
  assert.match(makefile, /beta: ci-static ci-consumers ci-race ci-coverage security integration integration-otel/u);
});

test("matrix artifact names are distinct and build caches cannot multiply per PR commit or cross mode/shard boundaries", () => {
  const cache = readFileSync(new URL("../.github/actions/setup-go/action.yml", import.meta.url), "utf8");
  const timing = readFileSync(new URL("../.github/actions/upload-ci-timings/action.yml", import.meta.url), "utf8");
  assert.match(timing, /github.job \}\}\$\{\{ inputs.suffix \}\}/u);
  assert.match(cache, /modules-key=\$base-modules-v2-\$DEPENDENCIES_HASH/u);
  assert.match(cache, /hashFiles\('go.mod', 'go.sum', 'go.work', 'go.work.sum', '\*\*\/go.mod', '\*\*\/go.sum'\)/u);
  assert.doesNotMatch(cache, /modules-key=.*(?:SOURCE_SHA|CACHE_SCOPE)/u);
  assert.match(cache, /build-key=\$base-build-\$CACHE_SCOPE-v2-\$DEPENDENCIES_HASH-\$SOURCE_SHA/u);
  assert.match(cache, /build-fallback=\$base-build-\$CACHE_SCOPE-v2-/u);
  assert.match(cache, /if: github.event_name == 'push' && github.ref == 'refs\/heads\/main'\n\s+uses: actions\/cache@v5/u);
  assert.match(cache, /if: github.event_name != 'push' \|\| github.ref != 'refs\/heads\/main'\n\s+uses: actions\/cache\/restore@v5/u);
  assert.equal([...cache.matchAll(/path: \$\{\{ steps.paths.outputs.build \}\}/gu)].length, 2);
  assert.equal([...cache.matchAll(/path: \$\{\{ steps.paths.outputs.modules \}\}/gu)].length, 1);
});
