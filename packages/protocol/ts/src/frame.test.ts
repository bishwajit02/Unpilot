import { describe, expect, it } from "vitest";
import { decodeFrame, encodeFrame, payloadBytes } from "./frame";
import { Channel, Msg } from "./generated";

describe("frame codec", () => {
  it("round-trips structured payloads", () => {
    const f = { channel: Channel.FS, type: Msg.FsWrite, seq: 42, payload: { id: 7, path: "main.py" } };
    expect(decodeFrame(encodeFrame(f))).toEqual(f);
  });

  it("round-trips raw bytes", () => {
    const bytes = new TextEncoder().encode("\x1b[31mhi");
    const out = decodeFrame(encodeFrame({ channel: 16, type: Msg.TermIn, seq: 1, payload: bytes }));
    expect(payloadBytes(out.payload)).toEqual(bytes);
  });

  it("encodes the u32 seq range", () => {
    const out = decodeFrame(encodeFrame({ channel: 0, type: Msg.Ping, seq: 0xffffffff, payload: null }));
    expect(out.seq).toBe(0xffffffff);
  });

  // Bytes produced by the Go encoder for MustNew(1, MsgFsWrite, 42, {id:7}) with a
  // one-key map — guards against TS/Go drift.
  it("decodes Go-encoded frames", () => {
    const goBytes = new Uint8Array([0x94, 0x01, 0x0c, 0x2a, 0x81, 0xa2, 0x69, 0x64, 0x07]);
    expect(decodeFrame(goBytes)).toEqual({ channel: 1, type: 12, seq: 42, payload: { id: 7 } });
  });

  it("rejects malformed frames", () => {
    expect(() => decodeFrame(new Uint8Array([0x93, 0, 1, 2]))).toThrow();
  });
});
