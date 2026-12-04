import { decode, encode } from "@msgpack/msgpack";

/** One protocol frame: msgpack [channel:u16, type:u8, seq:u32, payload]. */
export interface Frame<P = unknown> {
  channel: number;
  type: number;
  seq: number;
  payload: P;
}

export const MAX_FRAME_SIZE = 16 << 20;

export function encodeFrame(f: Frame): Uint8Array {
  const out = encode([f.channel, f.type, f.seq >>> 0, f.payload ?? null], {
    ignoreUndefined: true,
  });
  if (out.byteLength > MAX_FRAME_SIZE) throw new Error("protocol: frame too large");
  return out;
}

export function decodeFrame(data: ArrayBuffer | Uint8Array): Frame {
  const bytes = data instanceof Uint8Array ? data : new Uint8Array(data);
  const arr = decode(bytes);
  if (!Array.isArray(arr) || arr.length !== 4) {
    throw new Error("protocol: frame must be a 4-element array");
  }
  const [channel, type, seq, payload] = arr as [number, number, number, unknown];
  if (typeof channel !== "number" || typeof type !== "number" || typeof seq !== "number") {
    throw new Error("protocol: bad frame header");
  }
  return { channel, type, seq, payload };
}

/** Coerce a raw-bytes payload (term.out, run.stdout…) to Uint8Array. */
export function payloadBytes(p: unknown): Uint8Array {
  if (p instanceof Uint8Array) return p;
  if (typeof p === "string") return new TextEncoder().encode(p);
  if (p == null) return new Uint8Array();
  throw new Error("protocol: payload is not bytes");
}
