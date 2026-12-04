import { decodeFrame, encodeFrame, Msg, type Frame } from "@unpilot/protocol";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SessionSocket } from "./socket";

// Minimal in-memory WebSocket that plays the agent's side.
class FakeWS {
  static OPEN = 1;
  static last: FakeWS | null = null;
  readyState = 0;
  binaryType = "";
  sent: Frame[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: ArrayBuffer }) => void) | null = null;
  onclose: ((ev: { code: number; reason: string }) => void) | null = null;
  constructor(public url: string) {
    FakeWS.last = this;
    queueMicrotask(() => {
      this.readyState = 1;
      this.onopen?.();
    });
  }
  send(b: Uint8Array) {
    this.sent.push(decodeFrame(b));
  }
  close() {
    this.readyState = 3;
    this.onclose?.({ code: 1000, reason: "" });
  }
  deliver(f: Frame) {
    const b = encodeFrame(f);
    this.onmessage?.({ data: b.buffer.slice(b.byteOffset, b.byteOffset + b.byteLength) as ArrayBuffer });
  }
  drop() {
    this.readyState = 3;
    this.onclose?.({ code: 1006, reason: "network" });
  }
}

const welcome = { channel: 0, type: Msg.Welcome, seq: 1, payload: { sandbox: "sb", workspace_root: "/workspace", limits: {}, protocol: 1 } };

beforeEach(() => {
  vi.stubGlobal("WebSocket", FakeWS);
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function connected() {
  const tickets = vi.fn(async () => ({ url: "ws://x/session?token=t" }));
  const s = new SessionSocket(tickets);
  await s.connect();
  await vi.advanceTimersByTimeAsync(0);
  const ws = FakeWS.last!;
  expect(ws.sent[0].type).toBe(Msg.Hello);
  ws.deliver(welcome);
  return { s, ws, tickets };
}

describe("SessionSocket", () => {
  it("handshakes and correlates fs requests by id", async () => {
    const { s, ws } = await connected();
    expect(s.status).toBe("open");
    const p = s.request(1, Msg.FsRead, { path: "a.py" });
    const req = ws.sent.at(-1)!;
    expect(req.type).toBe(Msg.FsRead);
    const id = (req.payload as { id: number }).id;
    ws.deliver({ channel: 1, type: Msg.FsResult, seq: 2, payload: { id: id + 99, ok: true } }); // unrelated
    ws.deliver({ channel: 1, type: Msg.FsResult, seq: 3, payload: { id, ok: true, data: "x" } });
    await expect(p).resolves.toMatchObject({ ok: true, data: "x" });
  });

  it("routes dynamic channels to their handler", async () => {
    const { s, ws } = await connected();
    const got: Frame[] = [];
    const ch = s.openChannel((f) => got.push(f));
    expect(ch).toBeGreaterThanOrEqual(16);
    ws.deliver({ channel: ch, type: Msg.TermOut, seq: 5, payload: new Uint8Array([104, 105]) });
    ws.deliver({ channel: ch + 1, type: Msg.TermOut, seq: 6, payload: new Uint8Array([0]) });
    expect(got).toHaveLength(1);
  });

  it("rejects pending requests and reconnects with a fresh ticket", async () => {
    const { s, ws, tickets } = await connected();
    const opens: boolean[] = [];
    s.onOpen((re) => opens.push(re));
    const p = s.request(1, Msg.FsList, {});
    ws.drop();
    await expect(p).rejects.toThrow("connection lost");
    expect(s.status).toBe("reconnecting");
    await vi.advanceTimersByTimeAsync(300);
    expect(tickets).toHaveBeenCalledTimes(2);
    FakeWS.last!.deliver(welcome);
    expect(s.status).toBe("open");
    // Subscribing while open fires immediately (late-mounting terminals rely on
    // this); the reconnect then fires with reconnect=true.
    expect(opens).toEqual([false, true]);
  });
});
