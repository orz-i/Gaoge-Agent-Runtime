// Code generated from contracts/agent-runtime/v1/openapi.yaml; DO NOT EDIT.
export type RuntimeOperation = { readonly method: string; readonly path: string };
export const operations = {
  createAgentRun: (): RuntimeOperation => ({ method: "POST", path: "/agent-runs" }),
  getHarnessTurn: (turnID: string): RuntimeOperation => ({ method: "GET", path: "/harness/turns/" + encodeURIComponent(turnID) }),
  grantHarnessCallAllowance: (turnID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/allowance" }),
  resolveHarnessApproval: (turnID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/approval" }),
  streamHarnessTurnFeed: (turnID: string): RuntimeOperation => ({ method: "GET", path: "/harness/turns/" + encodeURIComponent(turnID) + "/feed" }),
  resolveHarnessInteraction: (turnID: string, interactionID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/interactions/" + encodeURIComponent(interactionID) }),
  listHarnessTurnItems: (turnID: string): RuntimeOperation => ({ method: "GET", path: "/harness/turns/" + encodeURIComponent(turnID) + "/items" }),
  pauseHarnessTurn: (turnID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/pause" }),
  resumeHarnessTurn: (turnID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/resume" }),
  getHarnessTurnState: (turnID: string): RuntimeOperation => ({ method: "GET", path: "/harness/turns/" + encodeURIComponent(turnID) + "/state" }),
  createHarnessSubtask: (turnID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/subtasks" }),
  resolveHarnessSubtaskApproval: (turnID: string, subtaskID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/subtasks/" + encodeURIComponent(subtaskID) + "/approval" }),
  cancelHarnessSubtask: (turnID: string, subtaskID: string): RuntimeOperation => ({ method: "POST", path: "/harness/turns/" + encodeURIComponent(turnID) + "/subtasks/" + encodeURIComponent(subtaskID) + "/cancel" }),
  getRun: (runID: string): RuntimeOperation => ({ method: "GET", path: "/runs/" + encodeURIComponent(runID) }),
  cancelRun: (runID: string): RuntimeOperation => ({ method: "POST", path: "/runs/" + encodeURIComponent(runID) + "/cancel" }),
  listRunEvents: (runID: string): RuntimeOperation => ({ method: "GET", path: "/runs/" + encodeURIComponent(runID) + "/events" }),
  streamRunFeed: (runID: string): RuntimeOperation => ({ method: "GET", path: "/runs/" + encodeURIComponent(runID) + "/feed" }),
};
