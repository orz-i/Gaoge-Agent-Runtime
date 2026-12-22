import { taskAgentModule } from "./go-task-agent-shards.mjs";

export const runtimeModule = "github.com/orz-i/Gaoge-Agent-Runtime";
export const modules = [".", taskAgentModule, "go/provider-transport"];
export const detachedModules = ["integration/continuation-e2e", "integration/otel-e2e"];
export const allGoModules = [...modules, ...detachedModules];

// Keep one coverage profile and one isolated consumer per root package group.
export const packageGroups = [
  "go/agent-runtime",
  "go/agent-runtime-provider",
  "go/agent-runtime-harness",
  "go/agent-runtime-harness-postgres",
  "go/agent-runtime-harness-sqlite",
  "go/agent-runtime-mcp",
  "go/agent-runtime-otel",
  "go/agent-runtime-a2a",
  "go/agent-runtime-acp",
  "go/agent-runtime-postgres",
  "go/agent-runtime-sqlite",
  "go/agent-runtime-redis",
  "go/agent-runtime-http",
];

// Internal packages need a CI owner, but are not importable release consumers.
export const internalRootGroups = ["go/internal"];
export const allRootGroups = [...packageGroups, ...internalRootGroups];
export const workspaceGroups = [...allRootGroups, ...modules.slice(1)];

// The same six CI shards cover distinct package groups. The root package glob
// is narrowed to each group, avoiding redundant all-package builds and keeping
// coverage ownership non-overlapping.
export const shards = {
  core: ["go/agent-runtime", "go/agent-runtime-postgres"],
  sqlite: ["go/agent-runtime-sqlite"],
  "harness-sqlite": ["go/agent-runtime-harness-sqlite"],
  "task-agent": [taskAgentModule],
  harness: ["go/agent-runtime-harness", "go/agent-runtime-harness-postgres"],
  adapters: ["go/agent-runtime-provider", "go/agent-runtime-mcp", "go/agent-runtime-otel",
    "go/agent-runtime-a2a", "go/agent-runtime-acp", "go/agent-runtime-redis",
    "go/agent-runtime-http", ...internalRootGroups, "go/provider-transport"],
};

export const raceShards = Object.fromEntries(Object.entries(shards).flatMap(([name, selected]) =>
  name === "task-agent"
    ? ["command", "oracle", "navigation", "treatment"].map((suffix) => [`task-agent-${suffix}`, [...selected]])
    : [[name, selected]]));
export const focusedRaceShards = Object.fromEntries(Object.entries(shards).map(([name, selected]) =>
  [name === "task-agent" ? "task-agent-focused" : name, selected]));

export function validateLayout(groups = shards) {
  const selected = Object.values(groups).flat();
  if (new Set(selected).size !== workspaceGroups.length || selected.length !== workspaceGroups.length ||
      workspaceGroups.some((group) => !selected.includes(group)) ||
      Object.values(groups).some((group) => !Array.isArray(group) || !group.length)) {
    throw new Error("Go shards must partition every workspace package group exactly once");
  }
}

export function selectTargets(mode, args) {
  validateLayout();
  if (!args.length) {
    if (mode === "tidy-check") return { selected: allGoModules, shard: null };
    if (mode === "fmt-check") return { selected: ["go"], shard: null };
    return { selected: workspaceGroups, shard: null };
  }
  const groups = mode === "race" ? { ...raceShards, ...focusedRaceShards } : shards;
  const match = args.length === 1 && /^--shard=([a-z-]+)$/u.exec(args[0]);
  const shard = match?.[1];
  if (!["test", "race", "coverage"].includes(mode) || !Object.hasOwn(groups, shard ?? "")) {
    throw new Error("only test/race/coverage accept one known --shard value");
  }
  return { selected: groups[shard], shard };
}

export const coverageProfileName = (group) => `${group.split("/").at(-1)}.out`;
