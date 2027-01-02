import {
  RuntimeClient,
  toolWaitPhase,
  type PendingToolDTO,
  type HarnessTurnSnapshotDTO,
  type RunEventPageDTO,
  type RunFeedEventDTO,
  type RunSnapshotDTO,
  type RuntimeKind,
  type StartAgentRunRequest,
} from "@orz-i/agent-runtime-client";

// Compiled against the packed declarations with NodeNext and skipLibCheck=false.
const client = new RuntimeClient({ baseURL: "https://runtime.example/api/v1" });
const request: StartAgentRunRequest = {
  thread: { kind: "conversation", id: "thread-1" },
  input: { content: "hello" },
  clientRunID: "client-run-1",
  maxModelOutputTokens: 1024,
};
const ceiling: number = request.maxModelOutputTokens;
const started: Promise<RunSnapshotDTO> = client.agent.start(request);
const snapshot: Promise<RunSnapshotDTO> = client.runs.get("run-1");
const pendingTool: PendingToolDTO = { kind: "external_result", callID: "call-1", toolKey: "test.external", ready: false };
const waitPhase: ReturnType<typeof toolWaitPhase> = "waiting_external_result";
const events: Promise<RunEventPageDTO> = client.runs.events("run-1", { afterSeq: 1, limit: 10 });
const cancelled: Promise<RunSnapshotDTO> = client.runs.cancel("run-1", { expectedRevision: 1 });
const feed: AsyncIterable<RunFeedEventDTO> = client.runs.feed("run-1", { afterSeq: 1 });
const hostKind: RuntimeKind = "host.custom_feature";
const turn: Promise<HarnessTurnSnapshotDTO> = client.harness.turns.get("turn-1");
const subtask: Promise<HarnessTurnSnapshotDTO> = client.harness.turns.cancelSubtask("turn-1", "child-1", "stop");
const approval: Promise<HarnessTurnSnapshotDTO> = client.harness.turns.resolveSubtaskApproval(
  "turn-1", "child-1", "checkpoint-1", "approve", "reviewed",
);
void [ceiling, started, snapshot, events, cancelled, feed, hostKind, turn, subtask, approval, pendingTool, waitPhase];
