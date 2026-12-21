import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { writeGoCoverageReport } from "./go-coverage-report.mjs";
import { allRootGroups, coverageProfileName, runtimeModule, selectTargets } from "./go-workspace-layout.mjs";
import { measureCI } from "./ci-timings.mjs";
import { runGoTests } from "./go-test-timings.mjs";
import { discoverTaskAgentRaceTests, taskAgentModule, taskAgentRaceRuns } from "./go-task-agent-shards.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

const mode = process.argv[2];
const supported = new Set([
  "fmt-check",
  "tidy-check",
  "build",
  "test",
  "race",
  "vet",
  "lint",
  "coverage",
  "vuln",
]);
if (!supported.has(mode)) {
  throw new Error(`usage: node scripts/go-workspace.mjs <${[...supported].join("|")}>`);
}
const { selected, shard } = selectTargets(mode, process.argv.slice(3));

const coverageDirectory = path.join(root, "coverage", "go");
const coverageProfiles = [];
if (mode === "coverage") {
  rmSync(coverageDirectory, { recursive: true, force: true });
  mkdirSync(coverageDirectory, { recursive: true });
}

for (const target of selected) {
  measureCI({ kind: "go-module", name: target, mode }, () => {
    const inRoot = allRootGroups.includes(target);
    const cwd = inRoot ? root : path.join(root, target);
    const pattern = inRoot ? `./${target}/...` : "./...";
    const test = (args) => target === taskAgentModule ? runGoTests(args, cwd) : run("go", args, cwd);
    console.log(`==> ${mode} ${target}`);
    if (mode === "fmt-check") {
      const output = run("gofmt", ["-l", "."], cwd, true);
      if (output.trim()) throw new Error(`gofmt required:\n${output}`);
    }
    if (mode === "tidy-check") checkTidy(cwd, target);
    if (mode === "build") run("go", ["build", "-o", process.platform === "win32" ? "NUL" : "/dev/null", pattern], cwd);
    if (mode === "test") test(["test", pattern, "-count=1"]);
    if (mode === "race") {
      if (shard && target === taskAgentModule) {
        const inventory = discoverTaskAgentRaceTests(cwd);
        for (const { args, expectedTests } of taskAgentRaceRuns(inventory, shard)) runGoTests(args, cwd, { expectedTests });
      } else test(["test", "-race", pattern, "-count=1"]);
    }
    if (mode === "vet") run("go", ["vet", pattern], cwd);
    if (mode === "lint") run("golangci-lint", ["run", pattern], cwd);
    if (mode === "coverage") {
      const profile = path.join(coverageDirectory, coverageProfileName(target));
      test(["test", pattern, "-count=1", "-covermode=atomic", `-coverpkg=${pattern}`, `-coverprofile=${profile}`]);
      coverageProfiles.push(profile);
    }
    if (mode === "vuln") {
      run("go", ["run", "golang.org/x/vuln/cmd/govulncheck@v1.8.0", pattern], cwd);
    }
  });
}

if (mode === "coverage") {
  if (shard) {
    // A shard never enforces a local floor: only the complete union is valid.
    writeFileSync(path.join(coverageDirectory, "manifest.json"), `${JSON.stringify({
      schemaVersion: 1, shard, commit: process.env.GITHUB_SHA ?? null, modules: selected,
    }, null, 2)}\n`);
  } else {
    writeGoCoverageReport(coverageProfiles.map((name) => ({ name, contents: readFileSync(name, "utf8") })), coverageDirectory);
  }
}

function checkTidy(cwd, target) {
  const env = { ...process.env, GOWORK: "off" };
  const args = ["mod", "tidy", "-diff"];
  if (target !== taskAgentModule) return run("go", args, cwd, false, env);

  // Resolve the development example against this checkout without rewriting
  // any tracked manifest or masking drift in the example's checksums.
  const temporary = mkdtempSync(path.join(root, ".task-agent-tidy-"));
  try {
    const modfile = path.join(temporary, "go.mod");
    const source = readFileSync(path.join(cwd, "go.mod"), "utf8");
    writeFileSync(modfile, `${source}\nreplace ${runtimeModule} => ../../../..\n`);
    copyFileSync(path.join(cwd, "go.sum"), path.join(temporary, "go.sum"));
    run("go", [...args, `-modfile=${modfile}`], cwd, false, env);
  } finally {
    rmSync(temporary, { recursive: true, force: true });
  }
}

function run(command, args, cwd, capture = false, env = process.env) {
  const result = spawnSync(command, args, {
    cwd,
    env,
    encoding: "utf8",
    shell: false,
    stdio: capture ? "pipe" : "inherit",
    maxBuffer: 100 * 1024 * 1024,
  });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    const error = new Error(`${command} ${args.join(" ")} failed with exit code ${result.status ?? 1}`);
    error.exitCode = result.status ?? 1;
    error.signal = result.signal;
    throw error;
  }
  return capture ? result.stdout ?? "" : "";
}
