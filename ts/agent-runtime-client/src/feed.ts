import type { HarnessItemKind, HarnessTurnFeedEventDTO, RunFeedEventDTO } from "./types.js";

export type FeedEvent = RunFeedEventDTO | HarnessTurnFeedEventDTO;
type Fields = Record<string, unknown>;
const common = ["seq", "type", "createdAt", "data", "delta", "message", "status", "terminal"] as const;
const runKeys = new Set<string>([...common, "runID", "revision"] satisfies Array<keyof RunFeedEventDTO>);
const turnKeys = new Set<string>([...common, "turnID", "itemID", "itemKind"] satisfies Array<keyof HarnessTurnFeedEventDTO>);
const itemKinds = {
  user_message: true, user_steering: true, agent_run: true, agent_message: true,
  tool: true, approval: true, delegation: true, agent_invocation: true, interaction: true,
  artifact: true, context: true, diagnostic: true, budget: true, subtask: true,
} satisfies Record<HarnessItemKind, true>;

function terminalMatches(event: Fields, terminalStatus?: string): boolean {
  if (terminalStatus === undefined) return event.terminal === undefined || event.terminal === false;
  return event.terminal === true && (event.status === undefined || event.status === terminalStatus);
}

// Run publishers may define progress events. Only Run lifecycle events end the stream.
export function isRunEvent(event: Fields, requested: string): event is Fields & RunFeedEventDTO {
  if (event.runID !== requested || !Object.keys(event).every(key => runKeys.has(key))) return false;
  if (event.revision !== undefined && !positiveSequence(event.revision)) return false;
  switch (event.type) {
    case "run.completed": return terminalMatches(event, "completed");
    case "run.failed": return terminalMatches(event, "failed");
    case "run.cancelled": return terminalMatches(event, "cancelled");
    default: return terminalMatches(event);
  }
}

export function isTurnEvent(event: Fields, requested: string): event is Fields & HarnessTurnFeedEventDTO {
  if (event.turnID !== requested || !Object.keys(event).every(key => turnKeys.has(key))) return false;
  if (event.itemID !== undefined || event.itemKind !== undefined) {
    return (event.type === "item.started" || event.type === "item.delta" || event.type === "item.completed") &&
      typeof event.itemID === "string" && event.itemID.trim() !== "" &&
      typeof event.itemKind === "string" && Object.hasOwn(itemKinds, event.itemKind) && terminalMatches(event);
  }
  switch (event.type) {
    case "turn.started":
    case "turn.waiting_input":
    case "turn.paused_budget":
    case "turn.paused_user": return terminalMatches(event);
    case "turn.completed": return terminalMatches(event, "completed");
    case "turn.failed": return terminalMatches(event, "failed");
    case "turn.cancelled": return terminalMatches(event, "cancelled");
    default: return false;
  }
}

function positiveSequence(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

function hasFeedFields(value: unknown): value is Fields {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const fields = value as Fields;
  return positiveSequence(fields.seq) && typeof fields.type === "string" && fields.type.trim() !== "" &&
    typeof fields.createdAt === "string" && /^\d{4}-\d{2}-\d{2}T\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/u.test(fields.createdAt) &&
    Number.isFinite(Date.parse(fields.createdAt)) &&
    [fields.delta, fields.message, fields.status].every(field => field === undefined || typeof field === "string");
}

export type FeedDecoder<T extends FeedEvent> = {
  requested: string;
  accepts: (value: Fields, requested: string) => value is Fields & T;
};

// JSON.parse keeps only the last occurrence of duplicate keys. Count members
// in the already syntax-checked envelope, ignoring strings and nested data.
function uniqueEnvelope(raw: string, event: Fields): boolean {
  let fields = 0;
  let depth = 0;
  let quoted = false;
  for (let i = 0; i < raw.length; i++) {
    const char = raw[i];
    if (char === '"') quoted = !quoted;
    else if (quoted) {
      if (char === "\\") i++;
    } else if (char === "{" || char === "[") depth++;
    else if (char === "}" || char === "]") depth--;
    else if (char === ":" && depth === 1) fields++;
  }
  return fields === Object.keys(event).length;
}

// Replay is at-least-once. Validate ownership before suppressing duplicates so
// a foreign event can never masquerade as a previously delivered sequence.
export function decodeFrame<T extends FeedEvent>(
  block: string, decoder: FeedDecoder<T>, afterSeq: number, invalid: () => Error,
): T | undefined {
  let id: string | undefined;
  const data: string[] = [];
  for (const line of block.split("\n")) {
    if (line.startsWith("id:")) {
      if (id !== undefined) throw invalid();
      id = line.slice(3).trimStart();
    } else if (line.startsWith("data:")) {
      data.push(line.slice(5).trimStart());
    } else if (line !== "" && !line.startsWith(":")) {
      throw invalid();
    }
  }
  if (data.length === 0 && id === undefined) return; // SSE heartbeat
  if (!data.length) throw invalid();
  const raw = data.join("\n");
  const value: unknown = JSON.parse(raw);
  if (!hasFeedFields(value) || !uniqueEnvelope(raw, value) || !decoder.accepts(value, decoder.requested) ||
      (id !== undefined && id !== String(value.seq))) throw invalid();
  if (value.seq === afterSeq && !value.terminal) return;
  if (value.seq !== afterSeq + 1) throw invalid();
  return value;
}

export class FeedReadError extends Error {
  constructor(readonly source: unknown) {
    super("SSE stream read failed");
  }
}

export async function* feedBlocks(body: ReadableStream<Uint8Array>, signal: AbortSignal): AsyncGenerator<string> {
  const reader = body.getReader();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  let buffer = "";
  let reachedEOF = false;
  let cancelRequested = false;
  const cancelReader = () => {
    if (reachedEOF || cancelRequested) return;
    cancelRequested = true;
    try {
      // reader.cancel() resolves pending read()s, but its own promise depends on
      // the stream's cancel hook, which may never settle. Observe errors without
      // awaiting that hook during shutdown.
      void reader.cancel().catch(() => {});
    } catch {
      // The stream can already be errored or have released its reader.
    }
  };
  signal.addEventListener("abort", cancelReader, { once: true });
  if (signal.aborted) cancelReader();
  try {
    while (!signal.aborted) {
      let chunk: ReadableStreamReadResult<Uint8Array>;
      try {
        chunk = await reader.read();
      } catch (error) {
        if (signal.aborted) return;
        // Only transport read failures are retryable, not JSON parsing errors.
        throw new FeedReadError(error);
      }
      if (signal.aborted) return;
      const { done, value } = chunk;
      buffer += decoder.decode(value, { stream: !done });
      buffer = buffer.replaceAll("\r\n", "\n");
      let boundary = buffer.indexOf("\n\n");
      while (boundary >= 0) {
        if (signal.aborted) return;
        yield buffer.slice(0, boundary);
        buffer = buffer.slice(boundary + 2);
        boundary = buffer.indexOf("\n\n");
      }
      if (done) {
        reachedEOF = true;
        // A disconnect before the blank line leaves an uncommitted frame.
        // Reconnect from the last complete delivery, even for parseable JSON.
        return;
      }
    }
  } finally {
    signal.removeEventListener("abort", cancelReader);
    cancelReader();
    reader.releaseLock();
  }
}
