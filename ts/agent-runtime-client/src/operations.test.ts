import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import type { operations } from "./operations.gen.js";
import { RuntimeClient } from "./runtime-client.js";

it("sends every public SDK operation to its advertised capability method and encoded path", async () => {
  const sent: { path: string; method?: string; accept: string | null }[] = [];
  const client = new RuntimeClient({ baseURL: "https://sdk.test/v1", fetch: async (url, init) => {
    sent.push({ path: new URL(String(url)).pathname, method: init?.method, accept: new Headers(init?.headers).get("Accept") });
    if (String(url).includes("/harness/turns/") && String(url).includes("/feed?")) {
      const event = { seq: 1, turnID: ids.turnID, type: "turn.completed", terminal: true, createdAt: "2026-08-17T00:00:00Z" };
      return new Response("id: 1\ndata: " + JSON.stringify(event) + "\n\n");
    }
    return new Response(null, { status: 204 });
  }});
  const ids: Record<string, string> = { turnID: "turn/1", runID: "run?2", interactionID: "ask#3", subtaskID: "child 4" };
  const { turnID, runID, interactionID, subtaskID } = ids;
  const t = client.harness.turns;
  const calls = {
    createAgentRun: () => client.agent.start({ thread: { kind: "conversation", id: "th" }, input: { content: "hello" }, maxModelOutputTokens: 1024 }),
    getRun: () => client.runs.get(runID),
    listRunEvents: () => client.runs.events(runID, { afterSeq: 2 }),
    cancelRun: () => client.runs.cancel(runID, { expectedRevision: 1 }),
    streamRunFeed: () => client.runs.feed(runID).next(),
    getHarnessTurn: () => t.get(turnID),
    getHarnessTurnState: () => t.state(turnID),
    listHarnessTurnItems: () => t.items(turnID, { limit: 4 }),
    streamHarnessTurnFeed: () => t.feed(turnID).next(),
    resolveHarnessApproval: () => t.resolveApproval(turnID, "cp", "approve"),
    grantHarnessCallAllowance: () => t.grantCallAllowance(turnID, 1, { modelCalls: 1 }),
    pauseHarnessTurn: () => t.pause(turnID, 1),
    resumeHarnessTurn: () => t.resume(turnID, 1),
    resolveHarnessInteraction: () => t.resolveInteraction(turnID, interactionID, {}),
    createHarnessSubtask: () => t.createSubtask(turnID, "member", "goal"),
    cancelHarnessSubtask: () => t.cancelSubtask(turnID, subtaskID),
    resolveHarnessSubtaskApproval: () => t.resolveSubtaskApproval(turnID, subtaskID, "cp", "approve"),
  } satisfies Record<keyof typeof operations, () => Promise<unknown>>;

  type Op = { operationId: keyof typeof calls; method: string; path: string };
  const advertised: Op[] = ["core", "agent", "harness"].flatMap((capability) => {
    const path = new URL("../../../contracts/agent-runtime/v1/capabilities/" + capability + ".json", import.meta.url);
    return (JSON.parse(readFileSync(path, "utf8")) as { operations: Op[] }).operations;
  });
  expect(advertised.map((op) => op.operationId).sort()).toEqual(Object.keys(calls).sort());
  for (const op of advertised) {
    sent.length = 0;
    await calls[op.operationId]();
    const path = op.path.replace(/\{(\w+)\}/g, (_all, key: string) => encodeURIComponent(ids[key]));
    expect(sent, op.operationId).toEqual([{ path: "/v1" + path, method: op.method.toUpperCase(),
      accept: op.operationId.startsWith("stream") ? "text/event-stream" : "application/json" }]);
  }
});
