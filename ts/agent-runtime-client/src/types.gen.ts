// Code generated from contracts/agent-runtime/v1/openapi.yaml; DO NOT EDIT.
export type ActorRefDTO = {
  actorID: string;
  tenantID: string;
};
export type CancelHarnessSubtaskRequest = {
  reason?: string;
};
export type CancelRunRequest = {
  expectedRevision: number;
  reason?: string;
};
export type CheckpointDTO = {
  createdAt: string;
  id: string;
  kind: string;
  payload: null;
  resolvedAt?: string | null;
  status: "pending" | "resolved";
};
export type CreateHarnessSubtaskRequest = {
  goal: string;
  memberID: string;
};
export type ErrorResponseDTO = {
  error: {
    code: string;
    message: string;
    requestID: string;
  };
};
export type EventDTO = {
  createdAt: string;
  data?: unknown;
  message?: string;
  seq: number;
  type: string;
};
export type GrantHarnessCallAllowanceRequest = {
  expectedTurnRevision: number;
  modelCalls?: number;
  toolCalls?: number;
} & ({
  modelCalls: number;
} | {
  toolCalls: number;
});
export type HarnessAgentInvocationDTO = {
  attempt: number;
  createdAt: string;
  errorCode?: string;
  errorDetail?: string;
  id: string;
  inputHash?: string;
  outputRefs: Array<HostRefDTO>;
  parentItemID?: string;
  revision: number;
  status: HarnessInvocationStatus;
  turnID: string;
  updatedAt: string;
};
export type HarnessApprovalDecision = "approve" | "reject";
export type HarnessBudgetDTO = {
  activeRuns: number;
  cancelled?: boolean;
  limits: RuntimeBudgetLimitsDTO;
  remaining: RuntimeBudgetUsageDTO;
  reserved: RuntimeBudgetUsageDTO;
  revision: number;
  scopeID: string;
  unfinishedDescendants?: number;
  unknownUsage?: boolean;
  usage: RuntimeBudgetUsageDTO;
  waitingRuns: number;
};
export type HarnessInteractionDTO = {
  applicationRef?: HostRefDTO;
  artifactRefs?: Array<HostRefDTO>;
  createdAt: string;
  id: string;
  invocationID: string;
  key: string;
  kind: HarnessInteractionKind;
  parentItemID?: string;
  presentation?: unknown;
  response?: unknown;
  revision: number;
  schema: unknown;
  status: HarnessInteractionStatus;
  turnID: string;
  updatedAt: string;
};
export type HarnessInteractionKind = "choice" | "confirmation" | "input";
export type HarnessInteractionStatus = "waiting" | "resolved";
export type HarnessInvocationStatus = HarnessTurnStatus;
export type HarnessItemDTO = {
  createdAt: string;
  hostRef?: HostRefDTO;
  id: string;
  invocationID?: string;
  kind: HarnessItemKind;
  parentItemID?: string;
  payload?: unknown;
  seq: number;
  status: HarnessItemStatus;
  turnID: string;
  updatedAt: string;
};
export type HarnessItemKind = "user_message" | "user_steering" | "agent_run" | "agent_message" | "tool" | "approval" | "delegation" | "agent_invocation" | "interaction" | "artifact" | "context" | "diagnostic" | "budget" | "subtask";
export type HarnessItemStatus = "started" | "waiting" | "completed" | "failed" | "cancelled";
export type HarnessSubtaskDTO = {
  approval?: {
    arguments: unknown;
    checkpointID: string;
    toolCallID: string;
    toolKey: string;
    toolName: string;
  };
  budget?: HarnessBudgetDTO;
  cancelAttempt?: number;
  cancelError?: string;
  cancelStatus?: "requested" | "failed" | "confirmed";
  endedAt?: string;
  errorCode?: string;
  errorDetail?: string;
  goal: string;
  id: string;
  kind: string;
  memberID?: string;
  memberRevision?: string;
  model?: string;
  parentID?: string;
  result?: unknown;
  runID?: string;
  startedAt?: string;
  status: "queued" | "running" | "waiting_input" | "waiting_budget" | "paused_budget" | "paused_user" | "completed" | "failed" | "cancelled";
  updatedAt?: string;
  usageKnown: boolean;
};
export type HarnessTimelinePageDTO = {
  items: Array<HarnessItemDTO>;
  nextAfterSeq: number;
};
export type HarnessTurnDTO = {
  createdAt: string;
  errorCode?: string;
  errorDetail?: string;
  hostTurn: HostRefDTO;
  id: string;
  revision: number;
  status: HarnessTurnStatus;
  updatedAt: string;
};
export type HarnessTurnFeedEventDTO = {
  createdAt: string;
  data?: unknown;
  delta?: string;
  itemID?: string;
  itemKind?: HarnessItemKind;
  message?: string;
  seq: number;
  status?: string;
  terminal?: boolean;
  turnID: string;
  type: "turn.started" | "turn.waiting_input" | "turn.paused_budget" | "turn.paused_user" | "turn.completed" | "turn.failed" | "turn.cancelled" | "item.started" | "item.delta" | "item.completed";
};
export type HarnessTurnSnapshotDTO = {
  budget?: HarnessBudgetDTO;
  interactions: Array<HarnessInteractionDTO>;
  invocations: Array<HarnessAgentInvocationDTO>;
  items: Array<HarnessItemDTO>;
  output?: ResultDTO;
  subtasks?: Array<HarnessSubtaskDTO>;
  turn: HarnessTurnDTO;
};
export type HarnessTurnStateDTO = {
  turn: HarnessTurnDTO;
};
export type HarnessTurnStatus = "accepted" | "running" | "waiting_input" | "paused_budget" | "paused_user" | "completed" | "failed" | "cancelled";
export type HostRefDTO = {
  id: string;
  kind: string;
};
export type PauseHarnessTurnRequest = {
  code?: string;
  expectedTurnRevision: number;
  reason?: string;
};
export type PendingToolDTO = {
  callID: string;
  deadlineAt?: string;
  kind: "external_result" | "child_terminal";
  ready: boolean;
  toolKey: string;
};
export type ResolveHarnessApprovalRequest = {
  checkpointID: string;
  comment?: string;
  decision: HarnessApprovalDecision;
};
export type ResolveHarnessInteractionRequest = {
  response: unknown;
};
export type ResolveHarnessSubtaskApprovalRequest = {
  checkpointID: string;
  comment?: string;
  decision: HarnessApprovalDecision;
};
export type ResultDTO = {
  content: unknown;
  contentType: string;
};
export type ResumeHarnessTurnRequest = {
  expectedTurnRevision: number;
  steeringID?: string;
  steeringNote?: string;
};
export type RunDTO = {
  actor: ActorRefDTO;
  budgetScopeID?: string;
  createdAt: string;
  deadlineAt?: string | null;
  endedAt?: string | null;
  errorCode?: string;
  errorDetail?: string;
  goal: string;
  id: string;
  kind: string;
  logicalParentRunID?: string;
  parentRunID?: string;
  requestID?: string;
  revision: number;
  status: "running" | "waiting_input" | "paused_budget" | "paused_user" | "completed" | "failed" | "cancelled";
  thread: ThreadRefDTO;
  updatedAt: string;
};
export type RunEventPageDTO = {
  eventHead: number;
  events: Array<EventDTO>;
};
export type RunFeedEventDTO = {
  createdAt: string;
  data?: unknown;
  delta?: string;
  message?: string;
  revision?: number;
  runID: string;
  seq: number;
  status?: string;
  terminal?: boolean;
  type: string;
};
export type RunSnapshotDTO = {
  checkpoint?: CheckpointDTO;
  eventHead: number;
  pendingTool?: PendingToolDTO;
  result?: ResultDTO;
  run: RunDTO;
  state: unknown;
};
export type RuntimeBudgetLimitsDTO = {
  maxChildRuns?: number;
  maxConcurrentDescendants?: number;
  maxConcurrentRuns?: number;
  maxCostUnits?: number;
  maxHostedToolCalls?: number;
  maxInputTokens?: number;
  maxLLMCalls?: number;
  maxOutputBytes?: number;
  maxOutputTokens?: number;
  maxStateBytes?: number;
  maxToolCalls?: number;
  maxTotalTokens?: number;
};
export type RuntimeBudgetUsageDTO = {
  cacheReadTokens?: number;
  cacheWriteTokens?: number;
  childRuns?: number;
  costUnits?: number;
  hostedToolCalls?: number;
  inputTokens?: number;
  llmCalls?: number;
  outputBytes?: number;
  outputTokens?: number;
  reasoningTokens?: number;
  stateBytes?: number;
  toolCalls?: number;
  totalTokens?: number;
};
export type StartAgentRunRequest = {
  clientRunID?: string;
  input: TextInputRequest;
  maxModelOutputTokens?: number;
  model?: string;
  thread: ThreadRequest;
  toolKeys?: Array<string>;
};
export type TextInputRequest = {
  content: string;
};
export type ThreadRefDTO = {
  id: string;
  kind: string;
};
export type ThreadRequest = {
  id: string;
  kind: string;
};
export type RuntimeKind = RunDTO["kind"];
export type RunStatus = RunDTO["status"];
