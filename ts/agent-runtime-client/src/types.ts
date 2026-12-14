import type { RunSnapshotDTO } from "./types.gen.js";
export * from "./types.gen.js";

// External/child waits retain the running lifecycle and never impersonate
// interaction or call-allowance pauses.
export function toolWaitPhase(snapshot: RunSnapshotDTO): "waiting_external_result" | "waiting_child" | "result_ready" | undefined {
  if (snapshot.run.status !== "running" || !snapshot.pendingTool) return undefined;
  if (snapshot.pendingTool.ready) return "result_ready";
  return snapshot.pendingTool.kind === "external_result" ? "waiting_external_result" : "waiting_child";
}
