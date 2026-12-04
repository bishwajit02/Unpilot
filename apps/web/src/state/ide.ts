import {
  Msg,
  payloadBytes,
  type CaseResult,
  type FSChanged,
  type FSEntry,
  type Frame,
  type RunExit,
  type RunVerdicts,
  type TestCase,
} from "@unpilot/protocol";
import { create } from "zustand";
import { api, type PracticeMode, type Workspace } from "../api";
import { Documents } from "../editor/docs";
import { dirname, isRunnable, joinPath } from "../editor/languages";
import { FsClient } from "../session/fs";
import { gatewayURL, SessionSocket, type SocketStatus } from "../session/socket";
import { output } from "./output";

export type BottomTab = "terminal" | "output" | "tests";

export interface TestFile {
  name: string; // "1"
  inPath: string;
  outPath: string;
}

export interface Notice {
  id: number;
  kind: "info" | "error";
  text: string;
}

interface RunState {
  running: boolean;
  file: string | null;
  channel: number | null;
  exit: RunExit | null;
  startedAt: number;
}

interface IDEState {
  workspace: Workspace | null;
  sandboxRuntime: string;
  socket: SessionSocket | null;
  fs: FsClient | null;
  docs: Documents | null;
  status: SocketStatus;
  statusDetail: string;

  entries: FSEntry[];
  tabs: string[];
  active: string | null;
  dirty: Record<string, boolean>;
  preview: boolean;
  bottomTab: BottomTab;
  stdin: string;
  interactive: boolean;
  run: RunState;
  tests: { running: boolean; results: CaseResult[] | null; error: string; compileMs: number };
  ports: number[];
  notices: Notice[];
  quickOpen: boolean;

  open(workspaceId: string): Promise<void>;
  close(): void;
  refreshTree(): Promise<void>;
  openFile(path: string, line?: number, col?: number): Promise<void>;
  closeTab(path: string): void;
  setActive(path: string): void;
  createFile(path: string): Promise<void>;
  createFolder(path: string): Promise<void>;
  renamePath(from: string, to: string): Promise<void>;
  deletePath(path: string): Promise<void>;
  runActive(): Promise<void>;
  stopRun(): void;
  sendStdin(text: string, eof?: boolean): void;
  runTests(): Promise<void>;
  addTestCase(input: string, expected: string): Promise<void>;
  testFiles(): TestFile[];
  setPracticeMode(mode: PracticeMode): Promise<void>;
  set<K extends keyof IDEState>(key: K, value: IDEState[K]): void;
  notify(kind: Notice["kind"], text: string): void;
  dismiss(id: number): void;
}

let noticeId = 1;
/** Monaco reveal requests for files that are still loading. */
export const pendingReveal = new Map<string, { line: number; col: number }>();

const emptyRun: RunState = { running: false, file: null, channel: null, exit: null, startedAt: 0 };

export const useIDE = create<IDEState>((set, get) => ({
  workspace: null,
  sandboxRuntime: "",
  socket: null,
  fs: null,
  docs: null,
  status: "connecting",
  statusDetail: "",
  entries: [],
  tabs: [],
  active: null,
  dirty: {},
  preview: false,
  bottomTab: "terminal",
  stdin: "",
  interactive: false,
  run: emptyRun,
  tests: { running: false, results: null, error: "", compileMs: 0 },
  ports: [],
  notices: [],
  quickOpen: false,

  set: (key, value) => set({ [key]: value } as Partial<IDEState>),

  notify(kind, text) {
    const id = noticeId++;
    set((s) => ({ notices: [...s.notices.slice(-3), { id, kind, text }] }));
    setTimeout(() => get().dismiss(id), kind === "error" ? 8000 : 4000);
  },
  dismiss: (id) => set((s) => ({ notices: s.notices.filter((n) => n.id !== id) })),

  async open(workspaceId) {
    get().close();
    const ws = await api.workspace(workspaceId);
    const socket = new SessionSocket(async () => {
      const t = await api.createSession(workspaceId);
      set({ sandboxRuntime: t.runtime });
      return { url: gatewayURL(t.gateway_url, t.token) };
    });
    const fs = new FsClient(socket);
    const docs = new Documents(
      fs,
      (path, dirty) => set((s) => ({ dirty: { ...s.dirty, [path]: dirty } })),
      (msg) => get().notify("error", msg),
    );
    set({ workspace: ws, socket, fs, docs, entries: [], tabs: [], active: null, dirty: {}, run: emptyRun, ports: [] });

    socket.onStatus((st) => set({ status: st, statusDetail: socket.lastError }));
    let treeTimer: ReturnType<typeof setTimeout> | null = null;
    socket.onFsEvent((f) => {
      if (f.type !== Msg.FsChanged) return;
      const c = f.payload as FSChanged;
      void docs.externalChange(c.path, c.kind);
      if (c.kind !== "write") {
        if (treeTimer) clearTimeout(treeTimer);
        treeTimer = setTimeout(() => void get().refreshTree(), 150);
      }
    });
    socket.onControl((f) => {
      if (f.type === Msg.PortOpened) {
        const p = (f.payload as { port: number }).port;
        set((s) => ({ ports: [...new Set([...s.ports, p])].sort((a, b) => a - b) }));
      } else if (f.type === Msg.PortClosed) {
        const p = (f.payload as { port: number }).port;
        set((s) => ({ ports: s.ports.filter((x) => x !== p) }));
      } else if (f.type === Msg.Error) {
        get().notify("error", (f.payload as { message: string }).message);
      }
    });
    socket.onOpen((reconnect) => {
      set({ ports: [] });
      void get().refreshTree().then(() => {
        if (!reconnect && get().tabs.length === 0) {
          const entry = defaultEntry(get().entries);
          if (entry) void get().openFile(entry);
        }
      });
      if (reconnect && get().run.running) {
        output.write("\r\n\x1b[33m[connection lost — the run was stopped]\x1b[0m\r\n");
        set({ run: { ...get().run, running: false } });
      }
    });
    await socket.connect();
  },

  close() {
    const { socket, docs } = get();
    socket?.close();
    docs?.disposeAll();
    set({ socket: null, fs: null, docs: null, workspace: null });
  },

  async refreshTree() {
    const fs = get().fs;
    if (!fs) return;
    try {
      set({ entries: await fs.list("", true) });
    } catch (e) {
      get().notify("error", `Could not list files: ${(e as Error).message}`);
    }
  },

  async openFile(path, line, col) {
    const docs = get().docs;
    if (!docs) return;
    if (line) pendingReveal.set(path, { line, col: col ?? 1 });
    try {
      await docs.open(path);
    } catch (e) {
      get().notify("error", `Could not open ${path}: ${(e as Error).message}`);
      return;
    }
    set((s) => ({ tabs: s.tabs.includes(path) ? s.tabs : [...s.tabs, path], active: path, preview: false }));
  },

  closeTab(path) {
    const { docs, tabs, active } = get();
    void docs?.save(path).then(() => docs.close(path));
    const i = tabs.indexOf(path);
    const next = tabs.filter((t) => t !== path);
    set({ tabs: next, active: active === path ? (next[Math.min(i, next.length - 1)] ?? null) : active });
  },

  setActive: (path) => set({ active: path, preview: false }),

  async createFile(path) {
    const fs = get().fs!;
    try {
      await fs.write(path, "");
      await get().refreshTree();
      await get().openFile(path);
    } catch (e) {
      get().notify("error", (e as Error).message);
    }
  },

  async createFolder(path) {
    try {
      await get().fs!.mkdir(path);
      await get().refreshTree();
    } catch (e) {
      get().notify("error", (e as Error).message);
    }
  },

  async renamePath(from, to) {
    const { fs, docs } = get();
    try {
      await docs!.flushAll();
      await fs!.rename(from, to);
      docs!.renamed(from, to);
      const remap = (p: string) => (p === from || p.startsWith(from + "/") ? to + p.slice(from.length) : p);
      set((s) => ({ tabs: s.tabs.map(remap), active: s.active ? remap(s.active) : null }));
      await get().refreshTree();
    } catch (e) {
      get().notify("error", (e as Error).message);
    }
  },

  async deletePath(path) {
    const { fs, docs } = get();
    try {
      await fs!.delete(path);
      const gone = (p: string) => p === path || p.startsWith(path + "/");
      for (const t of get().tabs.filter(gone)) docs!.close(t);
      set((s) => {
        const tabs = s.tabs.filter((t) => !gone(t));
        return { tabs, active: s.active && gone(s.active) ? (tabs[0] ?? null) : s.active };
      });
      await get().refreshTree();
    } catch (e) {
      get().notify("error", (e as Error).message);
    }
  },

  async runActive() {
    const { socket, docs, active, run, stdin, interactive } = get();
    if (!socket || !docs || run.running) return;
    if (!active || !isRunnable(active)) {
      get().notify("info", active ? `Can't run ${active}. Open a .py, .js, .ts, .cpp, .c or .sh file.` : "Open a file to run it.");
      return;
    }
    set({ bottomTab: "output", run: { running: true, file: active, channel: null, exit: null, startedAt: performance.now() } });
    output.clear();
    await docs.flushAll();

    const ch = socket.openChannel((f: Frame) => {
      switch (f.type) {
        case Msg.RunPhase: {
          const p = f.payload as { phase: string; command: string };
          output.write(`\x1b[2m$ ${p.command}\x1b[0m\r\n`);
          break;
        }
        case Msg.RunStdout:
          output.writeBytes(payloadBytes(f.payload));
          break;
        case Msg.RunStderr: {
          const b = payloadBytes(f.payload);
          // Colour plain stderr red; compilers already emit their own colours.
          if (b.includes(0x1b)) output.writeBytes(b);
          else output.write("\x1b[31m" + new TextDecoder().decode(b) + "\x1b[0m");
          break;
        }
        case Msg.RunExit: {
          const ex = f.payload as RunExit;
          socket.closeChannel(ch);
          output.write("\r\n" + exitLine(ex) + "\r\n");
          set({ run: { ...get().run, running: false, channel: null, exit: ex } });
          break;
        }
        case Msg.Error: {
          const e = f.payload as { message: string };
          output.write(`\r\n\x1b[31m${e.message}\x1b[0m\r\n`);
          socket.closeChannel(ch);
          set({ run: { ...get().run, running: false, channel: null } });
          break;
        }
      }
    });
    set({ run: { ...get().run, channel: ch } });
    const sent = socket.send(ch, Msg.RunStart, {
      file: active,
      stdin: interactive ? undefined : new TextEncoder().encode(stdin),
      interactive,
    });
    if (!sent) {
      socket.closeChannel(ch);
      output.write("\x1b[31mNot connected to the sandbox.\x1b[0m\r\n");
      set({ run: emptyRun });
    }
  },

  stopRun() {
    const { socket, run } = get();
    if (socket && run.channel != null) socket.send(run.channel, Msg.RunKill, {});
  },

  sendStdin(text, eof) {
    const { socket, run } = get();
    if (!socket || run.channel == null) return;
    if (text) {
      socket.send(run.channel, Msg.RunStdin, new TextEncoder().encode(text));
      output.write(`\x1b[36m${text.replace(/\n/g, "\r\n")}\x1b[0m`);
    }
    if (eof) socket.send(run.channel, Msg.RunStdin, new Uint8Array());
  },

  testFiles() {
    const { entries, active } = get();
    const dirs = [joinPath(active ? dirname(active) : "", "tests"), "tests"];
    const paths = new Set(entries.filter((e) => !e.dir).map((e) => e.path));
    for (const dir of dirs) {
      const found: TestFile[] = [];
      for (const p of paths) {
        const m = p.match(/^(.*)\/([^/]+)\.in$/);
        if (!m || m[1] !== dir) continue;
        const outPath = `${dir}/${m[2]}.out`;
        found.push({ name: m[2], inPath: p, outPath: paths.has(outPath) ? outPath : "" });
      }
      if (found.length) return found.sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
    }
    return [];
  },

  async runTests() {
    const { socket, fs, docs, active } = get();
    if (!socket || !fs || !docs || get().tests.running) return;
    if (!active || !isRunnable(active)) {
      get().notify("info", "Open the program you want to test first.");
      return;
    }
    const files = get().testFiles();
    if (!files.length) {
      get().notify("info", "No test cases yet. Add one below (saved as tests/N.in and tests/N.out).");
      return;
    }
    set({ bottomTab: "tests", tests: { running: true, results: null, error: "", compileMs: 0 } });
    await docs.flushAll();
    let cases: TestCase[];
    try {
      cases = await Promise.all(
        files.map(async (t) => ({ stdin: await fs.read(t.inPath), expected: t.outPath ? await fs.read(t.outPath) : "" })),
      );
    } catch (e) {
      set({ tests: { running: false, results: null, error: (e as Error).message, compileMs: 0 } });
      return;
    }
    let compileErr = "";
    const ch = socket.openChannel((f) => {
      if (f.type === Msg.RunStderr) compileErr += new TextDecoder().decode(payloadBytes(f.payload));
      if (f.type === Msg.RunVerdicts) {
        const v = f.payload as RunVerdicts;
        socket.closeChannel(ch);
        set({ tests: { running: false, results: v.results ?? [], error: v.error ? `${v.error}\n${compileErr}` : "", compileMs: v.compile_ms ?? 0 } });
      }
    });
    socket.send(ch, Msg.RunBatch, { file: active, cases });
  },

  async addTestCase(input, expected) {
    const fs = get().fs;
    if (!fs) return;
    const existing = get().testFiles();
    const dir = existing.length ? dirname(existing[0].inPath) : joinPath(get().active ? dirname(get().active!) : "", "tests");
    const n = existing.reduce((m, t) => Math.max(m, Number(t.name) || 0), 0) + 1;
    const withNL = (s: string) => (s.endsWith("\n") || s === "" ? s : s + "\n");
    try {
      await fs.write(`${dir}/${n}.in`, withNL(input));
      await fs.write(`${dir}/${n}.out`, withNL(expected));
      await get().refreshTree();
    } catch (e) {
      get().notify("error", (e as Error).message);
    }
  },

  async setPracticeMode(mode) {
    const ws = get().workspace;
    if (!ws) return;
    try {
      set({ workspace: await api.updateWorkspace(ws.id, { practice_mode: mode }) });
    } catch (e) {
      get().notify("error", (e as Error).message);
    }
  },
}));

function defaultEntry(entries: FSEntry[]): string | null {
  const files = entries.filter((e) => !e.dir).map((e) => e.path);
  for (const name of ["main.cpp", "main.py", "index.js", "main.ts", "index.html", "README.md"]) {
    if (files.includes(name)) return name;
  }
  return files.find((f) => !f.includes("/") && !f.startsWith(".")) ?? null;
}

export function exitLine(ex: RunExit): string {
  const color = ex.verdict === "OK" ? "32" : ex.verdict === "KILLED" ? "33" : "31";
  const parts = [`exit ${ex.code}`];
  if (ex.signal) parts.push(ex.signal);
  parts.push(`wall ${ex.wall_ms} ms`, `cpu ${ex.cpu_ms} ms`, `mem ${(ex.max_rss_kb / 1024).toFixed(1)} MiB`);
  if (ex.compile_ms) parts.push(`compile ${ex.compile_ms} ms`);
  if (ex.cached) parts.push("cached build");
  const label: Record<string, string> = {
    OK: "OK", RE: "Runtime error", TLE: "Time limit exceeded", MLE: "Memory limit exceeded",
    CE: "Compilation error", OLE: "Output limit exceeded", KILLED: "Stopped",
  };
  return `\x1b[1;${color}m● ${label[ex.verdict] ?? ex.verdict}\x1b[0m \x1b[2m${parts.join(" · ")}\x1b[0m`;
}
