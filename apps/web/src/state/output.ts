// A tiny sink between the run pipeline and the Output panel's xterm, so the
// store never holds DOM objects. Output written before the panel mounts is
// buffered (bounded) and replayed.
type Writer = { write(data: string | Uint8Array): void; clear(): void };

const MAX_BUFFER = 1 << 20;

class OutputSink {
  private target: Writer | null = null;
  private buffer: (string | Uint8Array)[] = [];
  private size = 0;

  attach(w: Writer) {
    this.target = w;
    for (const chunk of this.buffer) w.write(chunk);
  }

  detach(w: Writer) {
    if (this.target === w) this.target = null;
  }

  write(s: string) {
    this.push(s);
  }

  writeBytes(b: Uint8Array) {
    this.push(b);
  }

  clear() {
    this.buffer = [];
    this.size = 0;
    this.target?.clear();
  }

  private push(chunk: string | Uint8Array) {
    // Keep a copy so the panel can be remounted (tab switches) without loss.
    this.buffer.push(chunk);
    this.size += chunk.length;
    while (this.size > MAX_BUFFER && this.buffer.length > 1) {
      this.size -= this.buffer.shift()!.length;
    }
    this.target?.write(chunk);
  }
}

export const output = new OutputSink();
