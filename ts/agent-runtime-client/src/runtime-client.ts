import type {
  CancelRunRequest,
  ErrorResponseDTO,
  GrantHarnessCallAllowanceRequest,
  HarnessApprovalDecision,
  HarnessTurnFeedEventDTO,
  HarnessTurnSnapshotDTO,
  HarnessTurnStateDTO,
  HarnessTimelinePageDTO,
  PauseHarnessTurnRequest,
  ResumeHarnessTurnRequest,
  RunEventPageDTO,
  RunSnapshotDTO,
  RunFeedEventDTO,
} from "./types.js";
import { decodeFrame, feedBlocks, FeedReadError, isRunEvent, isTurnEvent, type FeedDecoder, type FeedEvent } from "./feed.js";
import { createAgentCapability } from "./capabilities/agent.js";
import { operations, type RuntimeOperation } from "./operations.gen.js";

export type RuntimeHeaders = HeadersInit | (() => HeadersInit | Promise<HeadersInit>);
export type RuntimeClientOptions = { baseURL: string; fetch?: typeof globalThis.fetch; headers?: RuntimeHeaders };
export type RequestOptions = { signal?: AbortSignal };
export type RunEventsOptions = RequestOptions & { afterSeq?: number; limit?: number };
export type HarnessTimelineOptions = RequestOptions & { afterSeq?: number; limit?: number };
type FeedOptions = RequestOptions & {
  afterSeq?: number;
  reconnectDelayMS?: number;
  maxReconnects?: number;
};
export type RunFeedOptions = FeedOptions & {
  onCursorExpired?: (snapshot: RunSnapshotDTO) => void | Promise<void>;
};
export type HarnessTurnFeedOptions = FeedOptions & {
  onCursorExpired?: (snapshot: HarnessTurnSnapshotDTO) => void | Promise<void>;
};

type FeedProtocol<T extends FeedEvent, S> = FeedDecoder<T> & {
  snapshotID: (snapshot: S) => string | undefined;
  drainedOn204: boolean;
  feed: RuntimeOperation;
  snapshot: RuntimeOperation;
  cursorExpiredCode: string;
  cursorHeadHeader: string;
  invalidResponseCode: string;
  disconnectedCode: string;
  feedName: string;
};

export class RuntimeAPIError extends Error {
  constructor(message: string, public readonly status: number, public readonly code: string, public readonly requestID: string) {
    super(message);
    this.name = "RuntimeAPIError";
  }
}

// AsyncGenerator.return() normally waits for any pending next() to finish.
// Expose a separate close path so callers can interrupt a suspended SSE read
// (and fetch) before the generator gets a chance to run its own finally block.
function interruptibleFeed<T extends FeedEvent>(
  factory: (signal: AbortSignal) => AsyncGenerator<T>,
  externalSignal?: AbortSignal,
): AsyncGenerator<T> {
  const controller = new AbortController();
  const source = factory(controller.signal);
  let closed = false;
  let started = false;
  const stopped = new Promise<IteratorResult<T>>((resolve) => {
    controller.signal.addEventListener("abort", () => resolve({ done: true, value: undefined }), { once: true });
  });
  const stop = () => {
    if (closed) return;
    closed = true;
    externalSignal?.removeEventListener("abort", onExternalAbort);
    controller.abort();
  };
  const shutdown = (value?: unknown) => {
    if (closed) return;
    stop();
    // The underlying generator may still be inside next(). Do not wait for a
    // non-cooperative fetch or ReadableStream cancellation to finish.
    void source.return(value).catch(() => {});
  };
  function onExternalAbort() { shutdown(); }

  return {
    async next(...args: [] | [unknown]) {
      if (closed) return { done: true, value: undefined };
      if (!started) {
        started = true;
        // Merely creating a feed must not retain a long-lived caller signal.
        // Subscribe only when the first next() actually starts consuming it.
        externalSignal?.addEventListener("abort", onExternalAbort, { once: true });
        // Covers a signal aborted before next(), including the subscription edge.
        if (externalSignal?.aborted) shutdown();
      }
      if (closed) return { done: true, value: undefined };
      try {
        const result = await Promise.race([source.next(...args), stopped]);
        if (closed) return { done: true, value: undefined };
        if (result.done) stop();
        else if (result.value.terminal) shutdown();
        return result;
      } catch (error) {
        if (closed) return { done: true, value: undefined };
        stop();
        throw error;
      }
    },
    return(value) {
      shutdown(value);
      return Promise.resolve({ done: true, value });
    },
    throw(error) {
      shutdown();
      return Promise.reject(error);
    },
    [Symbol.asyncIterator]() { return this; },
    [Symbol.asyncDispose]() {
      shutdown();
      return Promise.resolve();
    },
  };
}

export class RuntimeClient {
  readonly agent: ReturnType<typeof createAgentCapability>;
  readonly harness;
  readonly runs;
  private readonly fetcher: typeof globalThis.fetch;

  constructor(private readonly options: RuntimeClientOptions) {
    this.fetcher = options.fetch ?? globalThis.fetch.bind(globalThis);
    const capabilityRequest = <T>(op: RuntimeOperation, init: RequestInit = {}, request?: RequestOptions) =>
      this.request<T>(op, init, request);
    this.agent = createAgentCapability(capabilityRequest);
    this.harness = {
      turns: {
        get: (turnID: string, request?: RequestOptions) =>
          this.request<HarnessTurnSnapshotDTO>(operations.getHarnessTurn(turnID), {}, request),
        /** Lightweight committed state; use get() when Host output ACK matters. */
        state: (turnID: string, request?: RequestOptions) =>
          this.request<HarnessTurnStateDTO>(operations.getHarnessTurnState(turnID), {}, request),
        items: (turnID: string, options: HarnessTimelineOptions = {}) => {
          const parameters = new URLSearchParams();
          if (options.afterSeq !== undefined) parameters.set("afterSeq", String(options.afterSeq));
          if (options.limit !== undefined) parameters.set("limit", String(options.limit));
          const query = parameters.size > 0 ? `?${parameters.toString()}` : "";
          return this.request<HarnessTimelinePageDTO>(operations.listHarnessTurnItems(turnID), {}, options, query);
        },
        feed: (turnID: string, request?: HarnessTurnFeedOptions) => this.streamHarnessTurnFeed(turnID, request),
        grantCallAllowance: (
          turnID: string,
          expectedTurnRevision: number,
          increment: Partial<Omit<GrantHarnessCallAllowanceRequest, "expectedTurnRevision">>,
          request?: RequestOptions,
        ) => this.request<HarnessTurnSnapshotDTO>(
          operations.grantHarnessCallAllowance(turnID),
          { body: JSON.stringify({ expectedTurnRevision, ...increment }) },
          request,
        ),
        pause: (
          turnID: string,
          expectedTurnRevision: number,
          options: Omit<PauseHarnessTurnRequest, "expectedTurnRevision"> = {},
          request?: RequestOptions,
        ) => this.request<HarnessTurnSnapshotDTO>(
          operations.pauseHarnessTurn(turnID),
          { body: JSON.stringify({ expectedTurnRevision, ...options }) },
          request,
        ),
        resume: (
          turnID: string,
          expectedTurnRevision: number,
          options: Omit<ResumeHarnessTurnRequest, "expectedTurnRevision"> = {},
          request?: RequestOptions,
        ) => this.request<HarnessTurnSnapshotDTO>(
          operations.resumeHarnessTurn(turnID),
          { body: JSON.stringify({ expectedTurnRevision, ...options }) },
          request,
        ),
        resolveApproval: (
          turnID: string,
          checkpointID: string,
          decision: HarnessApprovalDecision,
          comment = "",
          request?: RequestOptions,
        ) => {
          if (!checkpointID || checkpointID.trim() !== checkpointID || checkpointID.length > 128) {
            throw new Error("an exact approval checkpointID is required");
          }
          return this.request<HarnessTurnSnapshotDTO>(
            operations.resolveHarnessApproval(turnID),
            { body: JSON.stringify({ checkpointID, decision, comment }) },
            request,
          );
        },
        resolveInteraction: (
          turnID: string,
          interactionID: string,
          response: unknown,
          request?: RequestOptions,
        ) => this.request<HarnessTurnSnapshotDTO>(
          operations.resolveHarnessInteraction(turnID, interactionID),
          { body: JSON.stringify({ response }) },
          request,
        ),
        createSubtask: (turnID: string, memberID: string, goal: string, request?: RequestOptions) =>
          this.request<HarnessTurnSnapshotDTO>(
            operations.createHarnessSubtask(turnID),
            { body: JSON.stringify({ memberID, goal }) }, request,
          ),
        cancelSubtask: (turnID: string, subtaskID: string, reason = "", request?: RequestOptions) =>
          this.request<HarnessTurnSnapshotDTO>(
            operations.cancelHarnessSubtask(turnID, subtaskID),
            { body: JSON.stringify({ reason }) }, request,
          ),
        resolveSubtaskApproval: (
          turnID: string, subtaskID: string, checkpointID: string,
          decision: HarnessApprovalDecision, comment = "", request?: RequestOptions,
        ) => this.request<HarnessTurnSnapshotDTO>(
          operations.resolveHarnessSubtaskApproval(turnID, subtaskID),
          { body: JSON.stringify({ checkpointID, decision, comment }) }, request,
        ),
      },
    };
    this.runs = {
      get: (runID: string, request?: RequestOptions) =>
        this.request<RunSnapshotDTO>(operations.getRun(runID), {}, request),
      events: (runID: string, options: RunEventsOptions = {}) => {
        const parameters = new URLSearchParams();
        if (options.afterSeq !== undefined) parameters.set("afterSeq", String(options.afterSeq));
        if (options.limit !== undefined) parameters.set("limit", String(options.limit));
        const query = parameters.size > 0 ? `?${parameters.toString()}` : "";
        return this.request<RunEventPageDTO>(operations.listRunEvents(runID), {}, options, query);
      },
      cancel: (runID: string, payload: CancelRunRequest, request?: RequestOptions) =>
        this.request<RunSnapshotDTO>(operations.cancelRun(runID), { body: JSON.stringify(payload) }, request),
      feed: (runID: string, request?: RunFeedOptions) => this.streamRunFeed(runID, request),
    };
  }

  private async headers(): Promise<Headers> {
    const source = typeof this.options.headers === "function" ? await this.options.headers() : this.options.headers;
    const headers = new Headers(source);
    headers.set("Accept", "application/json");
    return headers;
  }

  private url(path: string): string {
    return `${this.options.baseURL.replace(/\/$/, "")}${path}`;
  }

  private async request<T>(op: RuntimeOperation, init: RequestInit = {}, request?: RequestOptions, query = ""): Promise<T> {
    const headers = await this.headers();
    if (init.body) headers.set("Content-Type", "application/json");
    const response = await this.fetcher(this.url(op.path + query), { ...init, method: op.method, headers, signal: request?.signal });
    if (!response.ok) {
      throw await runtimeAPIError(response);
    }
    if (response.status === 204) return undefined as T;
    return response.json() as Promise<T>;
  }

  private streamHarnessTurnFeed(
    turnID: string,
    request: HarnessTurnFeedOptions = {},
  ): AsyncGenerator<HarnessTurnFeedEventDTO> {
    return interruptibleFeed((signal) => this.streamFeed<HarnessTurnFeedEventDTO, HarnessTurnSnapshotDTO>({
      requested: turnID,
      accepts: isTurnEvent,
      snapshotID: snapshot => snapshot?.turn?.id,
      drainedOn204: false,
      feed: operations.streamHarnessTurnFeed(turnID),
      snapshot: operations.getHarnessTurn(turnID),
      cursorExpiredCode: "harness.feed_cursor_expired",
      cursorHeadHeader: "x-harness-feed-head",
      invalidResponseCode: "harness.feed_invalid_response",
      disconnectedCode: "harness.feed_disconnected",
      feedName: "Harness Turn",
    }, { ...request, signal }), request.signal);
  }

  private streamRunFeed(runID: string, request: RunFeedOptions = {}): AsyncGenerator<RunFeedEventDTO> {
    return interruptibleFeed((signal) => this.streamFeed<RunFeedEventDTO, RunSnapshotDTO>({
      requested: runID,
      accepts: isRunEvent,
      snapshotID: snapshot => snapshot?.run?.id,
      drainedOn204: true,
      feed: operations.streamRunFeed(runID),
      snapshot: operations.getRun(runID),
      cursorExpiredCode: "runfeed.cursor_expired",
      cursorHeadHeader: "x-run-feed-head",
      invalidResponseCode: "runfeed.invalid_response",
      disconnectedCode: "runfeed.disconnected",
      feedName: "runtime",
    }, { ...request, signal }), request.signal);
  }

  private async openFeed(feed: RuntimeOperation, afterSeq: number, signal: AbortSignal): Promise<Response> {
    const headers = await this.headers();
    headers.set("Accept", "text/event-stream");
    signal.throwIfAborted();
    try {
      return await this.fetcher(this.url(feed.path + "?afterSeq=" + afterSeq), { method: feed.method, headers, signal });
    } catch (error) {
      throw new FeedReadError(error);
    }
  }

  private async *streamFeed<TEvent extends FeedEvent, TSnapshot>(
    protocol: FeedProtocol<TEvent, TSnapshot>,
    request: FeedOptions & { signal: AbortSignal; onCursorExpired?: (snapshot: TSnapshot) => void | Promise<void> },
  ): AsyncGenerator<TEvent> {
    let afterSeq = request.afterSeq ?? 0;
    if (!Number.isSafeInteger(afterSeq) || afterSeq < 0) throw new RangeError("afterSeq must be a non-negative safe integer");
    if (!protocol.requested || protocol.requested.trim() !== protocol.requested) throw new TypeError("Invalid feed identity");
    const reconnectDelayMS = Math.max(0, Math.trunc(request.reconnectDelayMS ?? 250));
    const maxReconnects = Math.max(0, Math.trunc(request.maxReconnects ?? 20));
    let reconnects = 0;

    const { signal, onCursorExpired } = request;
    while (!signal.aborted) {
      const controller = new AbortController();
      const onAbort = () => controller.abort(signal.reason);
      signal.addEventListener("abort", onAbort, { once: true });
      try {
        const response = await this.openFeed(protocol.feed, afterSeq, controller.signal);
        if (response.status === 204 && protocol.drainedOn204) return;
        const invalid = () => new RuntimeAPIError(
          protocol.feedName + " feed returned an invalid response", response.status,
          protocol.invalidResponseCode, response.headers.get("x-request-id") ?? "",
        );
        if (!response.ok) {
          const apiError = await runtimeAPIError(response);
          if (response.status === 404) throw new FeedReadError(apiError);
          if (response.status !== 409 || apiError.code !== protocol.cursorExpiredCode) throw apiError;
          const head = response.headers.get(protocol.cursorHeadHeader);
          const headSeq = Number(head);
          if (!onCursorExpired || head !== String(headSeq) ||
              !Number.isSafeInteger(headSeq) || headSeq <= afterSeq) throw apiError;
          signal.throwIfAborted();
          const snapshot = await this.request<TSnapshot>(protocol.snapshot, {}, { signal });
          signal.throwIfAborted();
          if (protocol.snapshotID(snapshot) !== protocol.requested) throw invalid();
          await onCursorExpired(snapshot);
          signal.throwIfAborted();
          afterSeq = headSeq;
          reconnects = 0;
          continue;
        }
        if (response.status !== 200 || !response.body) throw invalid();
        for await (const block of feedBlocks(response.body, signal)) {
          if (signal.aborted) return;
          const event = decodeFrame(block, protocol, afterSeq, invalid);
          if (!event) continue;
          // The consumer owns the object after yield. Capture trusted values first.
          const { seq, terminal } = event;
          yield event;
          afterSeq = seq;
          reconnects = 0;
          if (terminal) return;
        }
        // EOF without a terminal event uses the same budget as a transport failure.
        if (reconnects >= maxReconnects) {
          throw new RuntimeAPIError(protocol.feedName + " feed disconnected", 0, protocol.disconnectedCode, "");
        }
      } catch (error) {
        if (signal.aborted) return;
        if (!(error instanceof FeedReadError)) throw error;
        if (reconnects >= maxReconnects) throw error.source;
      } finally {
        controller.abort();
        signal.removeEventListener("abort", onAbort);
      }
      reconnects += 1;
      await reconnectDelay(reconnectDelayMS, signal);
    }
  }
}

async function runtimeAPIError(response: Response): Promise<RuntimeAPIError> {
  let payload: Partial<ErrorResponseDTO> = {};
  try {
    payload = await response.json() as ErrorResponseDTO;
  } catch {
    // Non-JSON failures use stable fallback values.
  }
  return new RuntimeAPIError(
    payload?.error?.message ?? `runtime request failed: ${response.status}`,
    response.status,
    payload?.error?.code ?? "runtime.internal",
    payload?.error?.requestID ?? response.headers.get("x-request-id") ?? "",
  );
}

function reconnectDelay(durationMS: number, signal?: AbortSignal): Promise<void> {
  if (durationMS <= 0 || signal?.aborted) return Promise.resolve();
  return new Promise((resolve) => {
    const finish = () => {
      globalThis.clearTimeout(timeout);
      signal?.removeEventListener("abort", finish);
      resolve();
    };
    const timeout = globalThis.setTimeout(finish, durationMS);
    signal?.addEventListener("abort", finish, { once: true });
  });
}
