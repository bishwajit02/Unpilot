import { Channel, Msg, type FSEntry, type SearchMatch } from "@unpilot/protocol";
import type { SessionSocket } from "./socket";

/** Promise wrapper over the fs.* channel. Paths are workspace-relative. */
export class FsClient {
  constructor(private s: SessionSocket) {}

  private async call<T>(type: number, payload: Record<string, unknown>): Promise<T> {
    const r = await this.s.request<T>(Channel.FS, type, payload);
    if (!r.ok) throw new Error(r.error || "fs error");
    return r.data as T;
  }

  list(path = "", recursive = true): Promise<FSEntry[]> {
    return this.call<FSEntry[] | null>(Msg.FsList, { path, recursive }).then((d) => d ?? []);
  }

  async read(path: string): Promise<string> {
    const data = await this.call<Uint8Array | null>(Msg.FsRead, { path });
    return new TextDecoder().decode(data ?? new Uint8Array());
  }

  write(path: string, content: string): Promise<void> {
    return this.call(Msg.FsWrite, { path, content: new TextEncoder().encode(content) });
  }

  mkdir(path: string): Promise<void> {
    return this.call(Msg.FsMkdir, { path });
  }

  rename(from: string, to: string): Promise<void> {
    return this.call(Msg.FsRename, { from, to });
  }

  delete(path: string): Promise<void> {
    return this.call(Msg.FsDelete, { path });
  }

  search(query: string, regex = false, glob = ""): Promise<SearchMatch[]> {
    return this.call<SearchMatch[] | null>(Msg.FsSearch, { query, regex, glob }).then((d) => d ?? []);
  }
}
