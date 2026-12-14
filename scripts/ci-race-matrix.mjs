import { appendFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { collectImpact, impactContext } from "./ci-impact.mjs";
import { focusedRaceShards, raceShards } from "./go-workspace-layout.mjs";
import { taskAgentModule } from "./go-task-agent-shards.mjs";

// Recompute the scope from the checkout. The optional shadow report is never
// a scheduling input. Unknown changes and missing Git evidence require full.
export function raceMatrix(context, options) {
  if (context.event !== "pull_request") return Object.keys(raceShards);
  const plan = collectImpact(context, options);
  const full = plan.recommendation === "full" || plan.affectedGoModules.includes(taskAgentModule);
  return Object.keys(full ? raceShards : focusedRaceShards);
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const shards = raceMatrix(impactContext([]));
  console.log(`Go race shards: ${shards.join(", ")}`);
  if (process.env.GITHUB_OUTPUT) appendFileSync(process.env.GITHUB_OUTPUT, `shards=${JSON.stringify(shards)}\n`);
}
