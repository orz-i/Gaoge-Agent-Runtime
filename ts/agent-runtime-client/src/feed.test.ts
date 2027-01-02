import { getEventListeners } from "node:events";
import { describe, expect, it, vi } from "vitest";
import { RuntimeClient } from "./runtime-client";
import type { RunFeedOptions } from "./runtime-client";

const createdAt = "2026-10-07T13:34:00.123456789Z";
const baseURL = "https://runtime.test";
const sse = (data: string) => new Response(data, { headers: { "content-type": "text/event-stream" } });

describe.each(["run", "turn"] as const)("%s feed protocol", (kind) => {
  const run = kind === "run";
  const id = run ? "runID" : "turnID";
  const invalid = { code: run ? "runfeed.invalid_response" : "harness.feed_invalid_response" };
  const expired = run ? "runfeed.cursor_expired" : "harness.feed_cursor_expired";
  const head = run ? "x-run-feed-head" : "x-harness-feed-head";
  const event = (seq: number, fields: Record<string, unknown> = {}) => ({
    seq, [id]: "requested", type: kind + ".started", createdAt, ...fields,
  });
  const terminal = { type: kind + ".completed", terminal: true, status: "completed" };
  const frame = (seq: number, fields?: Record<string, unknown>) =>
    "id: " + seq + "\ndata: " + JSON.stringify(event(seq, fields)) + "\n\n";
  const cursorExpired = (seq = "7", status = 409) => new Response(JSON.stringify({ error: { code: expired } }), {
    status, headers: { [head]: seq },
  });
  const snapshot = (identity: string) => Response.json({ [kind]: { id: identity } });
  function feed(fetch: typeof globalThis.fetch, options: Omit<RunFeedOptions, "onCursorExpired"> & {
    onCursorExpired?: () => void | Promise<void>;
  } = {}) {
    const client = new RuntimeClient({ baseURL, fetch });
    const request = { reconnectDelayMS: 0, maxReconnects: 0, ...options };
    return run ? client.runs.feed("requested", request) : client.harness.turns.feed("requested", request);
  }

  it("stops at a missing identity before a foreign terminal and releases the reader", async () => {
    const cancel = vi.fn();
    const abort = new AbortController();
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        const frames = frame(1, { [id]: undefined }) + frame(2, { ...terminal, [id]: "different" });
        controller.enqueue(new TextEncoder().encode(frames));
      },
      cancel,
    });
    const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValueOnce(new Response(body));
    const iterator = feed(fetch, { signal: abort.signal });
    await expect(iterator.next()).rejects.toMatchObject(invalid);
    expect(cancel).toHaveBeenCalledTimes(1);
    expect(body.locked).toBe(false);
    expect(fetch.mock.calls[0]?.[1]?.signal?.aborted).toBe(true);
    expect(getEventListeners(abort.signal, "abort")).toHaveLength(0);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("checks identity even on duplicate and terminal events, before any cursor change", async () => {
    for (const seq of [1, 2]) {
      const fetch = vi.fn().mockResolvedValueOnce(sse(frame(1) + frame(seq, { ...terminal, [id]: "different" })));
      const iterator = feed(fetch);
      expect((await iterator.next()).value?.seq).toBe(1);
      await expect(iterator.next()).rejects.toMatchObject(invalid);
      expect(fetch).toHaveBeenCalledTimes(1);
    }
  });

  it("rejects malformed DTOs without retrying or consuming a later valid frame", async () => {
    const malformed = [
      { seq: 0 }, { seq: 1.5 }, { seq: Number.MAX_SAFE_INTEGER + 1 }, { seq: "1" },
      { [id]: "" }, { [id]: null }, { [id]: "requested " }, { [run ? "turnID" : "runID"]: "requested" },
      { type: " " }, { type: 1 }, { type: undefined }, { delta: null }, { message: 1 }, { status: [] },
      { createdAt: undefined }, { createdAt: "yesterday" }, { createdAt: "2026-05-31" },
      { terminal: true }, { terminal: "false" }, { terminal: null },
      { ...terminal, status: "failed" }, { ...terminal, terminal: false }, { ...terminal, terminal: undefined },
      { ...terminal, type: run ? "turn.completed" : "run.completed" },
      ...(run
        ? [{ revision: -1 }, { revision: 1.5 }, { revision: 0 }]
        : [{ type: "turn.unknown" }, { type: "item.delta" }, { itemID: "item", itemKind: "tool" },
          { type: "item.completed", itemID: "item", itemKind: "invalid" },
          { type: "item.completed", itemID: "item", itemKind: "tool", terminal: true }]),
    ];
    for (const patch of malformed) {
      const fetch = vi.fn().mockResolvedValueOnce(sse(frame(1, patch) + frame(2, terminal)));
      await expect(feed(fetch, { maxReconnects: 2 }).next(), JSON.stringify(patch)).rejects.toMatchObject(invalid);
      expect(fetch).toHaveBeenCalledTimes(1);
    }
  });

  it("validates the SSE id, payload sequence and order independently", async () => {
    const badFrames = [
      frame(3, terminal), frame(1, terminal), frame(1),
      "bad-field: ignored\n" + frame(2),
      "id: 2\n" + frame(2), frame(2).replace("id: 2", "id: 3"), "id: 2\n\n",
    ];
    for (const raw of badFrames) {
      const fetch = vi.fn().mockResolvedValueOnce(sse(raw + frame(2, terminal)));
      const afterSeq = raw === frame(1) ? 2 : 1;
      await expect(feed(fetch, { afterSeq }).next()).rejects.toMatchObject(invalid);
      expect(fetch).toHaveBeenCalledTimes(1);
    }
  });

  it("rejects duplicate envelope fields without interpreting opaque data as envelope keys", async () => {
    const valid = frame(1, { ...terminal, data: { [id]: "opaque", nested: [{ text: '":\\"{[}]' }] } });
    for (const duplicate of ['"seq":3,', '"terminal":false,', '"' + id + '":"different",']) {
      const fetch = vi.fn().mockResolvedValueOnce(sse(valid.replace("{", "{" + duplicate)));
      await expect(feed(fetch).next()).rejects.toMatchObject(invalid);
    }
    const iterator = feed(async () => sse(valid));
    expect((await iterator.next()).value?.seq).toBe(1);
    expect((await iterator.next()).done).toBe(true);
  });

  it("retries only transient setup errors, from the last delivery", async () => {
    const fetch = vi.fn()
      .mockRejectedValueOnce(new Error("reset"))
      .mockResolvedValueOnce(Response.json({ error: { code: "not_found" } }, { status: 404 }))
      .mockResolvedValueOnce(sse(frame(2, terminal)));
    const iterator = feed(fetch, { afterSeq: 1, maxReconnects: 2, reconnectDelayMS: 1 });
    expect((await iterator.next()).value?.seq).toBe(2);
    expect((await iterator.next()).done).toBe(true);
    expect(fetch.mock.calls).toHaveLength(3);
    for (const [url, init] of fetch.mock.calls) {
      expect(url).toContain("afterSeq=1");
      expect(init.signal.aborted).toBe(true);
    }
  });

  it("releases the connection as soon as a terminal event is delivered", async () => {
    const cancel = vi.fn();
    const abort = new AbortController();
    const response = new Response(new ReadableStream<Uint8Array>({
      start(controller) { controller.enqueue(new TextEncoder().encode(frame(1, terminal))); },
      cancel,
    }));
    const iterator = feed(async () => response, { signal: abort.signal });
    expect((await iterator.next()).value?.terminal).toBe(true);
    expect(cancel).toHaveBeenCalledOnce();
    expect(getEventListeners(abort.signal, "abort")).toHaveLength(0);
    expect((await iterator.next()).done).toBe(true);
  });

  it("ignores heartbeats and same-sequence replay, never a gap or regressing sequence", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(sse(
      ": ping\n\n" + frame(1) + frame(1) + frame(2) + frame(1) + frame(3, terminal),
    ));
    const iterator = feed(fetch);
    expect((await iterator.next()).value?.seq).toBe(1);
    expect((await iterator.next()).value?.seq).toBe(2);
    await expect(iterator.next()).rejects.toMatchObject(invalid);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("accepts lifecycle endings while keeping item and tool completions nonterminal", async () => {
    const completed = run ? { type: "tool.completed", revision: 1 } :
      { type: "item.completed", itemID: "item", itemKind: "tool" };
    for (const status of ["completed", "failed", "cancelled"]) {
      const fetch = vi.fn().mockResolvedValueOnce(sse(
        frame(1, { ...completed, status: "completed" }) + frame(2, { type: kind + "." + status, status, terminal: true }),
      ));
      const iterator = feed(fetch);
      expect((await iterator.next()).value?.type).toBe(completed.type);
      expect((await iterator.next()).value?.status).toBe(status);
      expect((await iterator.next()).done).toBe(true);
    }
  });

  it("captures the sequence and terminal decision before handing a mutable event to the caller", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(sse(frame(1)))
      .mockResolvedValueOnce(sse(frame(2, terminal) + frame(3)));
    const iterator = feed(fetch, { maxReconnects: 1 });
    Object.assign((await iterator.next()).value, { seq: 99, terminal: true });
    const end = await iterator.next();
    expect(end.value?.seq).toBe(2);
    expect(fetch.mock.calls[1][0]).toContain("afterSeq=1");
    Object.assign(end.value, { terminal: false });
    expect((await iterator.next()).done).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("never commits a parseable terminal without the SSE delimiter at EOF", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(sse(frame(1) + frame(2, terminal).trimEnd()))
      .mockResolvedValueOnce(sse(frame(2, terminal)));
    const iterator = feed(fetch, { maxReconnects: 1 });
    expect((await iterator.next()).value?.seq).toBe(1);
    expect((await iterator.next()).value?.seq).toBe(2);
    expect((await iterator.next()).done).toBe(true);
    expect(fetch.mock.calls[1][0]).toContain("afterSeq=1");
  });

  it("does not reset the reconnect budget on replay", async () => {
    const fetch = vi.fn().mockImplementation(() => sse(frame(1)));
    const iterator = feed(fetch, { maxReconnects: 1 });
    expect((await iterator.next()).value?.seq).toBe(1);
    await expect(iterator.next()).rejects.toMatchObject({
      code: run ? "runfeed.disconnected" : "harness.feed_disconnected",
    });
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("requires a matching snapshot before handing it to the host", async () => {
    for (const bad of [snapshot("different"), Response.json({}), new Response(null, { status: 204 })]) {
      const restore = vi.fn();
      const fetch = vi.fn().mockResolvedValueOnce(cursorExpired()).mockResolvedValueOnce(bad);
      await expect(feed(fetch, { onCursorExpired: restore }).next()).rejects.toMatchObject(invalid);
      expect(restore).not.toHaveBeenCalled();
      expect(fetch).toHaveBeenCalledTimes(2);
    }
  });

  it("rejects malformed, stale or misclassified cursor heads without snapshot recovery", async () => {
    for (const response of [cursorExpired("2"), cursorExpired("7e1"), cursorExpired("7x"),
      cursorExpired("9007199254740992"), cursorExpired("7", 500)]) {
      const restore = vi.fn();
      const fetch = vi.fn().mockResolvedValueOnce(response);
      await expect(feed(fetch, { afterSeq: 2, onCursorExpired: restore }).next()).rejects.toMatchObject({ code: expired });
      expect(restore).not.toHaveBeenCalled();
      expect(fetch).toHaveBeenCalledTimes(1);
    }
  });

  it("binds the very first frame after snapshot recovery to the requested identity and next sequence", async () => {
    for (const raw of [frame(8, { ...terminal, [id]: "different" }), frame(9, terminal), frame(8, { [id]: undefined })]) {
      const restore = vi.fn();
      const fetch = vi.fn().mockResolvedValueOnce(cursorExpired()).mockResolvedValueOnce(snapshot("requested"))
        .mockResolvedValueOnce(sse(raw + frame(8, terminal)));
      await expect(feed(fetch, { onCursorExpired: restore }).next()).rejects.toMatchObject(invalid);
      expect(restore).toHaveBeenCalledOnce();
      expect(fetch.mock.calls[2][0]).toContain("afterSeq=7");
      expect(fetch).toHaveBeenCalledTimes(3);
    }
  });

  it("does not advance after a rejected snapshot callback or aborted restore", async () => {
    for (const aborting of [false, true]) {
      const abort = new AbortController();
      const restore = vi.fn(async () => {
        if (aborting) abort.abort();
        else throw new Error("store failed");
      });
      const fetch = vi.fn().mockResolvedValueOnce(cursorExpired()).mockResolvedValueOnce(snapshot("requested"));
      const next = feed(fetch, { signal: abort.signal, onCursorExpired: restore }).next();
      if (aborting) await expect(next).resolves.toMatchObject({ done: true });
      else await expect(next).rejects.toThrow("store failed");
      expect(getEventListeners(abort.signal, "abort")).toHaveLength(0);
      expect(fetch).toHaveBeenCalledTimes(2);
    }
  });

  it("does not deliver a snapshot returned after abort by a non-cooperative fetch", async () => {
    const abort = new AbortController();
    const restore = vi.fn();
    const fetch = vi.fn().mockResolvedValueOnce(cursorExpired()).mockImplementationOnce(() => {
      abort.abort();
      return snapshot("requested");
    });
    await expect(feed(fetch, { signal: abort.signal, onCursorExpired: restore }).next()).resolves.toMatchObject({ done: true });
    await new Promise(resolve => setTimeout(resolve, 0));
    expect(restore).not.toHaveBeenCalled();
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("validates the initial cursor and request identity before opening any connection", async () => {
    const fetch = vi.fn();
    for (const afterSeq of [NaN, -1, 1.5, Number.MAX_SAFE_INTEGER + 1]) {
      await expect(feed(fetch, { afterSeq }).next()).rejects.toThrow("afterSeq");
    }
    const client = new RuntimeClient({ baseURL, fetch });
    for (const name of ["", " ", " requested"]) {
      const iterator = run ? client.runs.feed(name) : client.harness.turns.feed(name);
      await expect(iterator.next()).rejects.toThrow("identity");
    }
    expect(fetch).not.toHaveBeenCalled();
  });
});

it("does not interpret a Harness 204 as a completed turn", async () => {
  const fetch = vi.fn().mockResolvedValueOnce(new Response(null, { status: 204 }));
  const client = new RuntimeClient({ baseURL, fetch });
  await expect(client.harness.turns.feed("turn").next()).rejects.toMatchObject({ code: "harness.feed_invalid_response" });
});
