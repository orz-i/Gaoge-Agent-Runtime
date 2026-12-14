import { spawnSync } from "node:child_process";

export const taskAgentModule = "go/agent-runtime-harness/examples/task-agent";
export const taskAgentRaceSeeds = {
  "task-agent-command": "TestQualityScriptedCommandEmitsContentFreeCalibrationAndRespectsCancellation",
  "task-agent-oracle": "TestQualitySuiteAllFortyCasesPassOfflineExecutionAndRecoveryOracle",
  "task-agent-navigation": "TestQualityExactIdentifierRetrievalPreservesDraftToolBudget",
  "task-agent-treatment": "TestGenericTreatmentPreservesAgentToolContextRecovery",
};

// Keep consumers of the same immutable fixture output in one test binary.
// Candidate navigation has its own expensive 24-case loop.
const heavyTests = {
  "task-agent-command": [
    "TestAcceptanceCommandRunsDistinctArtifactOracles",
    "TestAcceptanceReportRejectsPlannedProcessedAndOutcomeTampering",
    "TestAcceptanceStartedFailureCanStopBeforeArtifactOracle",
    "TestAcceptanceStopsAfterFirstFailedOutcomeAndKeepsOriginalDenominator",
  ],
  "task-agent-oracle": [
    "TestQualityCandidatesRecoverAllDistractorsViaRealAgentAndRecovery",
  ],
  "task-agent-navigation": [
    "TestAcceptanceCodeOracleRejectsPublicTestOverfit",
    "TestAcceptancePublicTestsMustCoverFinalSavedSource",
  ],
  "task-agent-treatment": [
    "TestAcceptanceTaskVariantsHaveDifferentFrozenIdentities",
  ],
};

export const taskAgentPackage = `github.com/orz-i/Gaoge-Agent-Runtime/${taskAgentModule}`;
export const taskAgentFullRaceOnlyTests = [...Object.values(taskAgentRaceSeeds), ...Object.values(heavyTests).flat()];

const identity = ({ package: pkg, test }) => JSON.stringify([pkg, test]);
const compare = (left, right) => identity(left) < identity(right) ? -1 : identity(left) > identity(right) ? 1 : 0;
const isTopLevel = (test) => typeof test === "string" && /^(?:Test|Example|Fuzz)[^\s/]*$/u.test(test);

function inventoryKeys(inventory) {
  if (!Array.isArray(inventory) || !inventory.length || inventory.some((entry) =>
    !entry || typeof entry.package !== "string" || !entry.package.trim() || !isTopLevel(entry.test))) {
    throw new Error("Go race inventory must contain nonempty package/top-level Test, Example, or Fuzz identities");
  }
  const keys = inventory.map(identity);
  if (new Set(keys).size !== keys.length) throw new Error("Go race inventory contains duplicate identities");
  return new Set(keys);
}

export function parseTaskAgentRaceInventory(output) {
  const packages = new Map();
  for (const line of output.split(/\r?\n/u).filter((line) => line.trim())) {
    let event;
    try {
      event = JSON.parse(line);
    } catch (cause) {
      throw new Error("invalid Go race inventory JSON", { cause });
    }
    if (!event || typeof event.Action !== "string") throw new Error("invalid Go race inventory event");
    if (event.Action === "fail") throw new Error("Go race inventory package failed");
    if (event.Action !== "output") continue;
    if (typeof event.Package !== "string" || !event.Package || typeof event.Output !== "string") {
      throw new Error("Go race inventory output requires a package and text");
    }
    packages.set(event.Package, (packages.get(event.Package) ?? "") + event.Output);
  }
  const inventory = [];
  for (const [pkg, text] of packages) {
    for (const name of text.split(/\r?\n/u)) {
      if (/^(?:Test|Example|Fuzz)\S*$/u.test(name)) inventory.push({ package: pkg, test: name });
    }
  }
  inventoryKeys(inventory);
  return inventory.sort(compare);
}

export function discoverTaskAgentRaceTests(cwd, { env = process.env, spawn = spawnSync } = {}) {
  const result = spawn("go", ["test", "-race", "-list", ".", "-json", "./..."], {
    cwd, env, encoding: "utf8", shell: false, stdio: ["ignore", "pipe", "inherit"], maxBuffer: 100 * 1024 * 1024,
  });
  if (result.error || result.status !== 0) {
    const error = new Error(`Go race inventory failed (${result.signal ?? result.status ?? "launch error"})`);
    error.exitCode = result.status > 0 ? result.status : 1;
    error.signal = result.signal;
    throw error;
  }
  return parseTaskAgentRaceInventory(result.stdout ?? "");
}

export function validateTaskAgentRaceShards(inventory, groups) {
  const available = inventoryKeys(inventory);
  const labels = Object.keys(taskAgentRaceSeeds);
  if (!groups || Object.keys(groups).length !== labels.length || labels.some((label) => !Object.hasOwn(groups, label))) {
    throw new Error("Go task-agent race partition must contain exactly the four known shards");
  }
  const assigned = new Set();
  for (const label of labels) {
    const entries = groups[label];
    if (!Array.isArray(entries) || !entries.length) throw new Error(`Go task-agent race shard ${label} is empty`);
    for (const entry of entries) {
      const key = identity(entry);
      if (!available.has(key)) throw new Error(`unknown Go task-agent race identity in ${label}: ${key}`);
      if (assigned.has(key)) throw new Error(`duplicate Go task-agent race identity: ${key}`);
      assigned.add(key);
    }
    if (!entries.some((entry) => entry.test === taskAgentRaceSeeds[label])) {
      throw new Error(`missing Go task-agent race seed in ${label}: ${taskAgentRaceSeeds[label]}`);
    }
  }
  if (assigned.size !== available.size) throw new Error("Go task-agent race partition is missing discovered identities");
}

export function partitionTaskAgentRaceTests(inventory) {
  inventoryKeys(inventory);
  const labels = Object.keys(taskAgentRaceSeeds);
  const groups = Object.fromEntries(labels.map((label) => [label, []]));
  const curated = new Map(labels.flatMap((label) =>
    [taskAgentRaceSeeds[label], ...heavyTests[label]].map((name) => [name, label])));
  let next = 0;
  for (const entry of [...inventory].sort(compare)) {
    const label = curated.get(entry.test) ?? labels[next++ % labels.length];
    groups[label].push(entry);
  }
  validateTaskAgentRaceShards(inventory, groups);
  return groups;
}

function focusedTests(inventory) {
  const available = inventoryKeys(inventory);
  const ordered = [...inventory].sort(compare);
  const deferred = new Set(taskAgentFullRaceOnlyTests.map((test) => identity({ package: taskAgentPackage, test })));
  if ([...deferred].some((key) => !available.has(key))) {
    console.warn("Reviewed task-agent test inventory changed, running the complete race inventory");
    return ordered;
  }
  const selected = ordered.filter((entry) => !deferred.has(identity(entry)));
  if (!selected.length) throw new Error("empty focused task-agent race inventory");
  return selected;
}

export function taskAgentRaceRuns(inventory, shard) {
  const selected = shard === "task-agent-focused" ? focusedTests(inventory) : partitionTaskAgentRaceTests(inventory)[shard];
  if (!Array.isArray(selected)) throw new Error(`unknown Go task-agent race shard: ${shard}`);
  const packages = new Map();
  for (const entry of selected) {
    if (!packages.has(entry.package)) packages.set(entry.package, []);
    packages.get(entry.package).push(entry);
  }
  return [...packages].map(([pkg, expectedTests]) => {
    const names = expectedTests.map(({ test }) => test.replace(/[.*+?^${}()|[\]\\]/gu, "\\$&"));
    return { args: ["test", "-race", pkg, "-count=1", `-run=^(?:${names.join("|")})$`], expectedTests };
  });
}
