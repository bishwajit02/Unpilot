// Session socket client (ARCHITECTURE.md §9.1): one WebSocket per open
// workspace, multiplexing control, fs, terminal and run channels. Handles
// request/response correlation, heartbeats and reconnect with backoff.
import {
  Channel,
  decodeFrame,
  encodeFrame,
  Msg,
  PROTOCOL_VERSION,
  type Frame,
  type ProtoError,
  type Result,
  type Welcome,
} from "@unpilot/protocol";

export type SocketStatus = "connecting" | "open" | "reconnecting" | "closed";

export interface Ticket {
  url: string; // absolute ws(s):// URL including token
}

type ChannelHandler = (f: Frame) => void;

interface Pending {
  resolve: (r: Result) => void;
  reject: (e: Error) => void;
  timer: ReturnType<typeof setTimeout>;
}

const HEARTBEAT_MS = 15_000;
const REQUEST_TIMEOUT_MS = 30_000;
const BACKOFF_MIN = 250;
const BACKOFF_MAX = 8_000;

export class SessionSocket {
  status: SocketStatus = "connecting";
  welcome: Welcome | null = null;
  lastError = "";

  private ws: WebSocket | null = null;
  private seq = 0;
  private reqId = 1;
  private nextChannel: number = Channel.FirstDynamic;
  private channels = new Map<number, ChannelHandler>();
  private pending = new Map<number, Pending>();
  private statusListeners = new Set<(s: SocketStatus) => void>();
  private openListeners = new Set<(reconnect: boolean) => void>();
  private controlListeners = new Set<ChannelHandler>();
  private fsListeners = new Set<ChannelHandler>();
  private heartbeat: ReturnType<typeof setInterval> | null = null;
  private backoff = BACKOFF_MIN;
  private everOpened = false;
  private closedByUser = false;

  constructor(private getTicket: () => Promise<Ticket>) {}

  // ---- lifecycle ----

  async connect(): Promise<void> {
    this.closedByUser = false;
    this.setStatus(this.everOpened ? "reconnecting" : "connecting");
    let ticket: Ticket;
    try {
      ticket = await this.getTicket();
    } catch (e) {
      this.lastError = e instanceof Error ? e.message : String(e);
      this.scheduleReconnect();
      return;
    }
    if (this.closedByUser) return;
    const ws = new WebSocket(ticket.url);
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    ws.onopen = () => {
      this.send(Channel.Control, Msg.Hello, { client: "unpilot-web", protocol: PROTOCOL_VERSION });
    };
    ws.onmessage = (ev) => this.onMessage(ev.data as ArrayBuffer);
    ws.onclose = (ev) => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.stopHeartbeat();
      this.failPending(new Error("connection lost"));
      if (this.closedByUser) {
        this.setStatus("closed");
        return;
      }
      this.lastError = ev.reason || `connection closed (${ev.code})`;
      this.scheduleReconnect();
    };
  }

  close(): void {
    this.closedByUser = true;
    this.stopHeartbeat();
    this.ws?.close(1000, "closed");
    this.ws = null;
    this.failPending(new Error("closed"));
    this.setStatus("closed");
  }

  private scheduleReconnect() {
    if (this.closedByUser) return;
    this.setStatus("reconnecting");
    const delay = this.backoff;
    this.backoff = Math.min(this.backoff * 2, BACKOFF_MAX);
    setTimeout(() => void this.connect(), delay);
  }

  private startHeartbeat() {
    this.stopHeartbeat();
    this.heartbeat = setInterval(() => this.send(Channel.Control, Msg.Ping, null), HEARTBEAT_MS);
  }

  private stopHeartbeat() {
    if (this.heartbeat) clearInterval(this.heartbeat);
    this.heartbeat = null;
  }

  private setStatus(s: SocketStatus) {
    this.status = s;
    for (const l of this.statusListeners) l(s);
  }

  // ---- events ----

  onStatus(fn: (s: SocketStatus) => void): () => void {
    this.statusListeners.add(fn);
    return () => this.statusListeners.delete(fn);
  }

  /** Called after each successful handshake; reconnect=true after the first. */
  onOpen(fn: (reconnect: boolean) => void): () => void {
    this.openListeners.add(fn);
    if (this.status === "open") fn(false);
    return () => this.openListeners.delete(fn);
  }

  onControl(fn: ChannelHandler): () => void {
    this.controlListeners.add(fn);
    return () => this.controlListeners.delete(fn);
  }

  onFsEvent(fn: ChannelHandler): () => void {
    this.fsListeners.add(fn);
    return () => this.fsListeners.delete(fn);
  }

  // ---- channels ----

  openChannel(handler: ChannelHandler): number {
    // Channels are u16; wrap within the dynamic range, skipping live ones.
    for (let i = 0; i < 0xffff; i++) {
      const ch = this.nextChannel;
      this.nextChannel = ch >= 0xffff ? Channel.FirstDynamic : ch + 1;
      if (!this.channels.has(ch)) {
        this.channels.set(ch, handler);
        return ch;
      }
    }
    throw new Error("out of channels");
  }

  closeChannel(ch: number) {
    this.channels.delete(ch);
  }

  get isOpen() {
    return this.status === "open" && this.ws?.readyState === WebSocket.OPEN;
  }

  send(channel: number, type: number, payload: unknown): boolean {
    const ws = this.ws;
    if (!ws || ws.readyState !== WebSocket.OPEN) return false;
    this.seq = (this.seq + 1) >>> 0;
    ws.send(encodeFrame({ channel, type, seq: this.seq, payload }));
    return true;
  }

  /** Sends a request with a fresh id and resolves with the matching result. */
  request<T = unknown>(channel: number, type: number, payload: Record<string, unknown> = {}): Promise<Result<T>> {
    const id = this.reqId++;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error("request timed out"));
      }, REQUEST_TIMEOUT_MS);
      this.pending.set(id, { resolve: resolve as (r: Result) => void, reject, timer });
      if (!this.send(channel, type, { ...payload, id })) {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(new Error("not connected"));
      }
    });
  }

  private failPending(err: Error) {
    for (const [id, p] of this.pending) {
      clearTimeout(p.timer);
      p.reject(err);
      this.pending.delete(id);
    }
  }

  private onMessage(data: ArrayBuffer) {
    let f: Frame;
    try {
      f = decodeFrame(data);
    } catch {
      return;
    }
    if (f.channel === Channel.Control) {
      this.onControlFrame(f);
      return;
    }
    if (f.channel === Channel.FS) {
      if (f.type === Msg.FsResult) this.resolve(f);
      else for (const l of this.fsListeners) l(f);
      return;
    }
    const h = this.channels.get(f.channel);
    if (h) h(f);
  }

  private onControlFrame(f: Frame) {
    switch (f.type) {
      case Msg.Welcome: {
        this.welcome = f.payload as Welcome;
        const reconnect = this.everOpened;
        this.everOpened = true;
        this.backoff = BACKOFF_MIN;
        this.lastError = "";
        this.startHeartbeat();
        this.setStatus("open");
        for (const l of this.openListeners) l(reconnect);
        break;
      }
      case Msg.ControlResult:
        this.resolve(f);
        break;
      case Msg.Error: {
        const e = f.payload as ProtoError;
        if (e.id && this.pending.has(e.id)) {
          const p = this.pending.get(e.id)!;
          clearTimeout(p.timer);
          this.pending.delete(e.id);
          p.reject(new Error(e.message));
        }
        for (const l of this.controlListeners) l(f);
        break;
      }
      default:
        for (const l of this.controlListeners) l(f);
    }
  }

  private resolve(f: Frame) {
    const r = f.payload as Result;
    const p = this.pending.get(r.id);
    if (!p) return;
    clearTimeout(p.timer);
    this.pending.delete(r.id);
    p.resolve(r);
  }
}

/** Resolves the gateway URL returned by the API against the page origin. */
export function gatewayURL(gatewayPath: string, token: string): string {
  const u = new URL(gatewayPath, window.location.href);
  u.protocol = u.protocol === "https:" ? "wss:" : u.protocol === "http:" ? "ws:" : u.protocol;
  u.searchParams.set("token", token);
  return u.toString();
}
