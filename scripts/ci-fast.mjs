import { execFileSync, spawnSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { collectImpact, impactContext } from "./ci-impact.mjs";
import { ownerOf } from "./ci-impact-policy.mjs";
import { runtimeModule, workspaceGroups } from "./go-workspace-layout.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const core = "go/agent-runtime";
const harness = "go/agent-runtime-harness";
const stores = [core + "/memory", core + "-sqlite", core + "-postgres"];
const hostStores = [harness + "-sqlite", harness + "-postgres"];
const covered = new Set([core, harness, ...stores.slice(1), ...hostStores]);
const prefix = `${runtimeModule}/`;
const goPath = (group) => "./" + group;

// The Fast profile is deliberately not the Full coverage union. For a scoped
// change, add its reverse consumers; on conservative Full fallback, add known
// directly touched package groups. The fixed native floor is never skipped.
export function additionalFastModules(plan) {
  const selected = plan.recommendation === "full" ? plan.changes.map(({ path: file }) => ownerOf(file)) : plan.affectedGoModules;
  return workspaceGroups.filter((group) => selected.includes(group) && !covered.has(group));
}

// A successful go test with no matching tests, or a skipped real-engine test,
// is not evidence. Require actual PASS for each fixed package/test identity.
export function missingRequiredPasses(events, expected, modulePrefix = prefix) {
  const passed = new Set(events.filter((event) => event.Action === "pass" && event.Test)
    .map((event) => event.Package + "/" + event.Test));
  return expected.filter(([pkg, name]) => !passed.has(modulePrefix + pkg + "/" + name));
}

function go(args, { json = false, detached } = {}) {
  const result = spawnSync("go", args, { cwd: detached ? path.join(root, detached) : root,
    env: detached ? { ...process.env, GOWORK: "off" } : process.env, encoding: "utf8", shell: false,
    stdio: json ? ["ignore", "pipe", "inherit"] : "inherit", maxBuffer: 64 * 1024 * 1024 });
  if (!json) {
    if (result.error || result.status !== 0) throw new Error(`go ${args[0]} failed: ${result.error?.message ?? result.status}`);
    return;
  }
  const events = (result.stdout ?? "").split("\n").filter(Boolean).map((line) => JSON.parse(line));
  for (const event of events) if (event.Output) process.stdout.write(event.Output);
  if (result.error || result.status !== 0) throw new Error(`go ${args[0]} failed: ${result.error?.message ?? result.status}`);
  return events;
}

function contracts(packages, pattern, expected, race = true, detached) {
  const events = go(["test", ...(race ? ["-race"] : []), "-json", "-count=1", "-run", pattern, ...packages.map(goPath)], { json: true, detached });
  const missing = missingRequiredPasses(events, expected, detached ? "" : prefix);
  if (missing.length) throw new Error("required Fast tests did not pass: " + missing.map((pair) => pair.join("/")).join(", "));
}

export function runFast(plan, profile = "all") {
  if (!["all", "core", "native"].includes(profile)) throw new Error("unknown Fast profile");
  if (profile !== "core" && !process.env.TEST_POSTGRES_DSN?.trim()) throw new Error("Fast native requires actual TEST_POSTGRES_DSN");
  console.log(`Draft Fast CI: profile=${profile}; impact=${plan.recommendation}; Full merge gate remains separate.`);
  if (profile !== "native") {
    // Cover all Core packages except the long-running native Memory matrix.
    // Memory's original authority cases run with both actual database engines.
    const corePackages = execFileSync("go", ["list", goPath(core) + "/..."], { cwd: root, encoding: "utf8" })
      .trim().split("\n").filter((pkg) => pkg && pkg !== prefix + stores[0]);
    if (![core + "/kernel", core + "/agent", core + "/budget"].every((pkg) => corePackages.includes(prefix + pkg))) {
      throw new Error("incomplete Core package discovery");
    }
    go(["test", "-count=1", ...corePackages]);
    contracts([harness], "^Test(AgentSession|FirstPartyLifecycle|NativeAuthorityCutover|NativeInteractionReceipt|RootRetry|NativeCancellationRejects)",
      [[harness, "TestAgentSessionToolApprovalAndOwnerBoundResolution"],
        [harness, "TestFirstPartyLifecycleNamedApprovalInputsAndBudget/approve_returned-cut"],
        [harness, "TestNativeInteractionReceiptCutReplaysOnlyVerifiedOutcome"]], false);
    const additional = additionalFastModules(plan);
    if (additional.length) go(["test", "-count=1", ...additional.map((group) => goPath(group) + "/...")]);
  }
  if (profile !== "core") {
    const effectSuites = ["TestNativeEffectConformance", "TestNativeEffectConformance", "TestRealPostgresNativeEffectConformance"];
    contracts(stores, "^(" + [...new Set(effectSuites)].join("|") + ")$/^(approval|commit-boundaries|original-effect-recovery|tool-original-receipt)$",
      stores.flatMap((pkg, index) => ["approval", "commit-boundaries", "original-effect-recovery", "tool-original-receipt"]
        .map((scenario) => [pkg, effectSuites[index] + "/" + scenario])));
    contracts([...stores.slice(1), hostStores[0]],
      "^Test(EffectAdmissionCommitRollbackSQLite|RealPostgresEffectAdmissionCommitRollback|ExecutionBudgetAtomic|RealPostgresExecutionBudgetAtomic|NativeAuthorityCutoverSQLite|SQLiteRejectedHostedReceiptPreservesOriginalQuota)$",
      [[stores[1], "TestEffectAdmissionCommitRollbackSQLite"], [stores[2], "TestRealPostgresEffectAdmissionCommitRollback"],
        [stores[1], "TestExecutionBudgetAtomic"], [stores[2], "TestRealPostgresExecutionBudgetAtomic"],
        [hostStores[0], "TestNativeAuthorityCutoverSQLite"], [hostStores[0], "TestSQLiteRejectedHostedReceiptPreservesOriginalQuota"]]);
    const crossStore = ["TestRealPostgresNativeAuthorityCutover", "TestRealPostgresRejectedHostedReceiptPreservesOriginalQuota"];
    contracts(["."], `^(${crossStore.join("|")})$`, crossStore.map((name) => ["example.com/agent-runtime-continuation-e2e", name]),
      true, "integration/continuation-e2e");
  }
  console.log(`Draft Fast ${profile} contracts passed (not Full CI).`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2);
  const profile = args[0]?.startsWith("--profile=") ? args.shift().slice("--profile=".length) : "all";
  runFast(collectImpact(impactContext(args), { cwd: root }), profile);
}
