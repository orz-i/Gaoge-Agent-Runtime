import { allGoModules, detachedModules, runtimeModule, shards, workspaceGroups } from "./go-workspace-layout.mjs";

const groups = [...workspaceGroups, ...detachedModules];
const owners = [...groups].sort((a, b) => b.length - a.length);
const coveragePolicy = `complete-${workspaceGroups.length}-package-group-union-required`;
const prefix = `${runtimeModule}/`;
const persistent = new Set(["go/agent-runtime", "go/agent-runtime-postgres", "go/agent-runtime-sqlite",
  "go/agent-runtime-redis", "go/agent-runtime-harness-postgres", "go/agent-runtime-harness-sqlite", "integration/continuation-e2e"]);
export const ownerOf = (file) => owners.find((group) => file === group || file.startsWith(`${group}/`));

export function validChangedPath(file) {
  return typeof file === "string" && file.length > 0 && !/[\x00-\x1f\x7f\\]/u.test(file) &&
    !file.startsWith("/") && file.split("/").every((segment) => segment && segment !== "." && segment !== "..");
}

// Validate actual module identities, then over-approximate package edges from
// all Go sources (including tests and platform-specific files) at this ref.
export function dependencyGraph(readModule, sourceLines) {
  for (const module of allGoModules) {
    const source = readModule(module).replace(/\/\/[^\r\n]*/gu, "");
    const expected = module === "." ? runtimeModule : detachedModules.includes(module)
      ? `example.com/agent-runtime-${module.split("/").at(-1)}` : prefix + module;
    if (source.match(/^module\s+(\S+)/mu)?.[1] !== expected) throw new Error("unknown module identity");
    if (source.replace(/^module\s+\S+/mu, "").includes(prefix)) throw new Error("unknown internal module dependency");
  }
  const graph = Object.fromEntries(groups.map((group) => [group, []]));
  const seen = new Set();
  for (const [file, line] of sourceLines) {
    const group = ownerOf(file);
    if (!group) throw new Error("unknown Go source owner");
    if (line.startsWith("package ")) seen.add(group);
    for (const [reference] of line.matchAll(/github\.com\/orz-i\/Gaoge-Agent-Runtime\/[A-Za-z0-9_./-]+/gu)) {
      const target = ownerOf(reference.slice(prefix.length));
      if (!target) throw new Error("unknown internal Go package dependency");
      if (target !== group && !graph[group].includes(target)) graph[group].push(target);
    }
  }
  if (seen.size !== groups.length) throw new Error("incomplete Go source inventory");
  return graph;
}

export function reverseClosure(direct, graphs) {
  if (!Array.isArray(direct) || direct.some((group) => !groups.includes(group)) || !Array.isArray(graphs) || !graphs.length) {
    throw new Error("missing or invalid dependency graphs/groups");
  }
  for (const graph of graphs) {
    if (!graph || Object.keys(graph).length !== groups.length || groups.some((group) =>
      !Array.isArray(graph[group]) || graph[group].some((dependency) => !groups.includes(dependency)))) {
      throw new Error("incomplete dependency graph");
    }
  }
  const affected = new Set(direct);
  let changed = true;
  while (changed) {
    changed = false;
    for (const group of groups) {
      if (!affected.has(group) && graphs.some((graph) => graph[group].some((dependency) => affected.has(dependency)))) {
        affected.add(group);
        changed = true;
      }
    }
  }
  return groups.filter((group) => affected.has(group));
}

// Preserve the v1 plan's directory-valued fields for the race and Fast planners.
export function fullImpact(reason, changes = [], context = {}) {
  return {
    schemaVersion: 1, mode: "shadow", execution: "full", context,
    changes, recommendation: "full", reasons: [reason],
    directGoModules: [], affectedGoModules: workspaceGroups, detachedGoModules: detachedModules,
    affectedShards: Object.keys(shards), typescript: true,
    checks: ["metadata", "static", "go-unit-and-race", "go-consumers", "typescript-and-packed-consumer",
      "real-engine-integration", "collector-policy-unchanged", "security", "codeql", "dependency-review", "description"],
    coveragePolicy,
  };
}

export function analyzeImpact(changes, graphs, context = {}) {
  if (!Array.isArray(changes) || !changes.length) return fullImpact("empty-or-unavailable-diff", [], context);
  if (changes.some((change) => !change || !["A", "C", "D", "M", "T", "U", "X", "B"].includes(change.status) || !validChangedPath(change.path))) {
    return fullImpact("invalid-change-record", [], context);
  }
  if (new Set(changes.map((change) => change.path)).size !== changes.length) return fullImpact("duplicate-change-record", changes, context);
  if (context.event !== "pull_request") return fullImpact("non-pr-always-full", changes, context);
  const direct = new Set();
  const kinds = new Set();
  const checks = new Set(["metadata", "security", "codeql", "dependency-review", "description"]);
  for (const { path: file, status } of changes) {
    if (!["A", "D", "M"].includes(status)) return fullImpact("ambiguous-file-status", changes, context);
    if (file.startsWith(".github/") || file.startsWith("scripts/") ||
        ["Makefile", "go.work", "go.work.sum", ".golangci.yml", "package.json", "pnpm-workspace.yaml", "docker-compose.test.yml"].includes(file)) {
      return fullImpact("global-ci-or-tooling", changes, context);
    }
    if (file === "VERSION" || file === "agent-runtime-boundary.json" || file === "CHANGELOG.md" || file === "ts/agent-runtime-client/package.json" ||
        file.startsWith("docs/releases/") || /(?:^|\/)(?:go\.mod|go\.sum|VERSION)$/u.test(file)) {
      return fullImpact("dependency-or-release-boundary", changes, context);
    }
    if (file.startsWith("contracts/") || file === "docs/a2a.md" || file.startsWith("docs/audits/fixtures/")) {
      return fullImpact("shared-or-executable-contract", changes, context);
    }
    const owner = ownerOf(file);
    if (owner) {
      if (persistent.has(owner)) return fullImpact("core-or-persistence-risk", changes, context);
      direct.add(owner);
      kinds.add("go");
    } else if (file.startsWith("ts/agent-runtime-client/") || file === "pnpm-lock.yaml") {
      kinds.add("typescript");
    } else if ((file.startsWith("docs/") && file.endsWith(".md")) ||
        ["README.md", "CONTRIBUTING.md", "CODE_OF_CONDUCT.md", "SECURITY.md", "SUPPORT.md"].includes(file)) {
      kinds.add("documentation");
    } else {
      return fullImpact("unknown-path", changes, context);
    }
  }
  let closure;
  try {
    closure = reverseClosure([...direct], graphs);
  } catch {
    return fullImpact("dependency-analysis-unavailable", changes, context);
  }
  const affectedGoModules = workspaceGroups.filter((group) => closure.includes(group));
  const detachedGoModules = detachedModules.filter((module) => closure.includes(module));
  if (closure.length) {
    checks.add("static");
    checks.add("go-unit-and-race");
    checks.add("go-consumers");
  }
  if (closure.includes("integration/continuation-e2e") || closure.some((module) => persistent.has(module))) checks.add("real-engine-integration");
  if (closure.includes("integration/otel-e2e")) checks.add("collector-contract");
  const typescript = kinds.has("typescript") || closure.includes("go/agent-runtime-http");
  if (typescript) {
    checks.add("static");
    checks.add("typescript-and-packed-consumer");
  }
  return {
    schemaVersion: 1, mode: "shadow", execution: "full", context, changes,
    recommendation: kinds.size === 1 ? [...kinds][0] : "mixed",
    reasons: ["advisory-only-not-a-skip-decision"], directGoModules: groups.filter((group) => direct.has(group)),
    affectedGoModules, detachedGoModules,
    affectedShards: Object.keys(shards).filter((shard) => shards[shard].some((module) => affectedGoModules.includes(module))),
    typescript, checks: [...checks], coveragePolicy,
  };
}

const escape = (value) => String(value).replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;")
  .replace(/[\\`*_{}\[\]()#+.!|]/gu, "\\$&").replace(/[\r\n]/gu, " ");

export function impactSummary(plan) {
  return `## CI impact analysis (shadow only)\n\n` +
    `**No job or test is skipped by this report. The required race planner selects the task-agent profile independently.**\n\n` +
    `Advisory category: ${escape(plan.recommendation)}. Reasons: ${plan.reasons.map(escape).join(", ")}.\n\n` +
    `Focused Go candidates: ${plan.affectedGoModules.map(escape).join(", ") || "none"}.\n\n` +
    `Detached E2E candidates: ${plan.detachedGoModules.map(escape).join(", ") || "none"}.\n\n` +
    `TypeScript candidate: ${plan.typescript ? "yes" : "no"}. Coverage still requires all 15 package groups.\n\n` +
    `| Changed path (up to 60) | Status |\n| --- | --- |\n` +
    plan.changes.slice(0, 60).map((change) => `| ${escape(change.path)} | ${escape(change.status)} |\n`).join("") +
    `\nChanged files: ${plan.changes.length}. Full plan is in the JSON artifact; this is not a performance/skip guarantee.\n`;
}
