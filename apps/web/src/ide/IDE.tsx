import { useEffect, useRef, useState } from "react";
import type { PracticeMode } from "../api";
import { basename, isRunnable } from "../editor/languages";
import { useIDE, type BottomTab } from "../state/ide";
import { EditorPane } from "./EditorPane";
import { FileTree } from "./FileTree";
import { OutputPanel } from "./OutputPanel";
import { QuickOpen } from "./QuickOpen";
import { TerminalPanel } from "./TerminalPanel";
import { TestsPanel } from "./TestsPanel";

function useStoredNumber(key: string, initial: number): [number, (n: number) => void] {
  const [v, setV] = useState(() => {
    const s = Number(localStorage.getItem(key));
    return Number.isFinite(s) && s > 0 ? s : initial;
  });
  return [v, (n) => { setV(n); localStorage.setItem(key, String(Math.round(n))); }];
}

/** Drag handle; calls onDrag with the pointer delta along the axis. */
function Splitter({ axis, onDrag }: { axis: "x" | "y"; onDrag: (delta: number) => void }) {
  const last = useRef(0);
  return (
    <div
      className={`${axis === "x" ? "w-1 cursor-col-resize" : "h-1 cursor-row-resize"} shrink-0 bg-slate-800/60 transition-colors hover:bg-emerald-500/60`}
      onPointerDown={(e) => {
        e.currentTarget.setPointerCapture(e.pointerId);
        last.current = axis === "x" ? e.clientX : e.clientY;
      }}
      onPointerMove={(e) => {
        if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
        const pos = axis === "x" ? e.clientX : e.clientY;
        onDrag(pos - last.current);
        last.current = pos;
      }}
    />
  );
}

export function IDE({ workspaceId, onExit }: { workspaceId: string; onExit: () => void }) {
  const open = useIDE((s) => s.open);
  const close = useIDE((s) => s.close);
  const [error, setError] = useState("");
  const [sideW, setSideW] = useStoredNumber("unpilot.layout.side", 240);
  const [bottomH, setBottomH] = useStoredNumber("unpilot.layout.bottom", 280);

  useEffect(() => {
    open(workspaceId).catch((e: Error) => setError(e.message));
    return () => close();
  }, [workspaceId, open, close]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey;
      if (mod && e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        void useIDE.getState().runActive();
      } else if (mod && e.key === "Enter" && e.shiftKey) {
        e.preventDefault();
        void useIDE.getState().runTests();
      } else if (mod && e.key.toLowerCase() === "p" && !e.shiftKey) {
        e.preventDefault();
        useIDE.getState().set("quickOpen", true);
      } else if (mod && e.key === "`") {
        e.preventDefault();
        useIDE.getState().set("bottomTab", "terminal");
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  if (error) {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-3 text-slate-300">
        <p className="text-red-300">{error}</p>
        <button className="rounded bg-slate-800 px-3 py-1" onClick={onExit}>Back to workspaces</button>
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col bg-[#0b1120] text-slate-200">
      <Header onExit={onExit} />
      <div className="flex min-h-0 flex-1">
        <aside style={{ width: sideW }} className="shrink-0 overflow-hidden border-r border-slate-800 bg-slate-950">
          <FileTree />
        </aside>
        <Splitter axis="x" onDrag={(d) => setSideW(Math.min(520, Math.max(160, sideW + d)))} />
        <main className="flex min-w-0 flex-1 flex-col">
          <div className="min-h-0 flex-1">
            <EditorPane />
          </div>
          <Splitter axis="y" onDrag={(d) => setBottomH(Math.min(window.innerHeight - 160, Math.max(120, bottomH - d)))} />
          <BottomPanel height={bottomH} />
        </main>
      </div>
      <StatusBar />
      <QuickOpen />
      <Notices />
    </div>
  );
}

function Header({ onExit }: { onExit: () => void }) {
  const ws = useIDE((s) => s.workspace);
  const active = useIDE((s) => s.active);
  const run = useIDE((s) => s.run);
  const tests = useIDE((s) => s.tests);
  const { runActive, stopRun, runTests } = useIDE.getState();
  const runnable = active ? isRunnable(active) : false;
  return (
    <header className="flex h-11 shrink-0 items-center gap-3 border-b border-slate-800 bg-slate-950 px-3">
      <button onClick={onExit} className="flex items-center gap-2 text-sm font-semibold text-slate-100" title="All workspaces">
        <img src="/favicon.svg" className="h-5 w-5" alt="" /> Unpilot
      </button>
      <span className="text-slate-600">/</span>
      <span className="truncate text-sm text-slate-300">{ws?.name ?? "…"}</span>
      <div className="flex-1" />
      {run.running ? (
        <button className="rounded bg-red-600 px-3 py-1 text-xs font-medium text-white hover:bg-red-500" onClick={stopRun}>
          ■ Stop
        </button>
      ) : (
        <button
          className="rounded bg-emerald-600 px-3 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-40"
          disabled={!runnable}
          title={runnable ? `Run ${basename(active!)} (Ctrl+Enter)` : "Open a runnable file"}
          onClick={() => void runActive()}
        >
          ▶ Run{active && runnable ? ` ${basename(active)}` : ""}
        </button>
      )}
      <button
        className="rounded bg-slate-800 px-3 py-1 text-xs text-slate-200 hover:bg-slate-700 disabled:opacity-40"
        disabled={!runnable || tests.running}
        title="Run test cases (Ctrl+Shift+Enter)"
        onClick={() => void runTests()}
      >
        ✓ Tests
      </button>
    </header>
  );
}

function BottomPanel({ height }: { height: number }) {
  const tab = useIDE((s) => s.bottomTab);
  const wsId = useIDE((s) => s.workspace?.id);
  const set = useIDE((s) => s.set);
  const run = useIDE((s) => s.run);
  const tests = useIDE((s) => s.tests);
  const tabs: { id: BottomTab; label: string; badge?: string }[] = [
    { id: "terminal", label: "Terminal" },
    { id: "output", label: "Output", badge: run.running ? "●" : run.exit ? run.exit.verdict : undefined },
    { id: "tests", label: "Tests", badge: tests.results ? `${tests.results.filter((r) => r.verdict === "AC").length}/${tests.results.length}` : undefined },
  ];
  return (
    <section style={{ height }} className="flex shrink-0 flex-col border-t border-slate-800 bg-[#0b1120]">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b border-slate-800 px-2 text-xs">
        {tabs.map((t) => (
          <button
            key={t.id}
            className={`rounded px-2.5 py-1 ${tab === t.id ? "bg-slate-800 text-slate-100" : "text-slate-400 hover:text-slate-200"}`}
            onClick={() => set("bottomTab", t.id)}
          >
            {t.label}
            {t.badge && <span className={`ml-1.5 ${t.badge === "OK" || /^(\d+)\/\1$/.test(t.badge) ? "text-emerald-400" : t.badge === "●" ? "text-amber-400" : "text-red-400"}`}>{t.badge}</span>}
          </button>
        ))}
      </div>
      <div className="min-h-0 flex-1">
        {/* Mount only once the workspace is known: the panel restores its
            terminal ids from per-workspace sessionStorage on first render. */}
        {wsId && <TerminalPanel key={wsId} visible={tab === "terminal"} />}
        <OutputPanel visible={tab === "output"} />
        <TestsPanel visible={tab === "tests"} />
      </div>
    </section>
  );
}

function StatusBar() {
  const status = useIDE((s) => s.status);
  const detail = useIDE((s) => s.statusDetail);
  const ws = useIDE((s) => s.workspace);
  const runtime = useIDE((s) => s.sandboxRuntime);
  const ports = useIDE((s) => s.ports);
  const setMode = useIDE((s) => s.setPracticeMode);
  const color = status === "open" ? "bg-emerald-400" : status === "closed" ? "bg-slate-500" : "bg-amber-400 animate-pulse";
  const label = status === "open" ? "Connected" : status === "connecting" ? "Starting sandbox…" : status === "reconnecting" ? "Reconnecting…" : "Disconnected";
  return (
    <footer className="flex h-6 shrink-0 items-center gap-4 border-t border-slate-800 bg-slate-950 px-3 text-[11px] text-slate-400">
      <span className="flex items-center gap-1.5" title={detail}>
        <span className={`h-2 w-2 rounded-full ${color}`} /> {label}
      </span>
      {runtime && (
        <span title={runtime === "docker" ? "Plain Docker (runc) isolation: development only" : "Sandbox runtime"} className={runtime === "docker" ? "text-amber-400" : ""}>
          sandbox: {runtime}
        </span>
      )}
      <span title="This workspace has no AI: no assistant, no model completions, and the sandbox can't reach AI APIs.">AI-free ✓</span>
      {ports.length > 0 && <span title="Port previews arrive in v0.2">ports: {ports.join(", ")}</span>}
      <div className="flex-1" />
      {ws && (
        <label className="flex items-center gap-1" title="Practice mode (enforcement arrives in v0.3)">
          mode
          <select
            className="rounded bg-transparent text-slate-300 outline-none hover:bg-slate-800"
            value={ws.practice_mode}
            onChange={(e) => void setMode(e.target.value as PracticeMode)}
          >
            <option value="normal">Normal</option>
            <option value="focus">Focus</option>
            <option value="interview">Interview</option>
          </select>
        </label>
      )}
      <span>Ctrl+P files · Ctrl+Enter run · Ctrl+` terminal</span>
    </footer>
  );
}

function Notices() {
  const notices = useIDE((s) => s.notices);
  const dismiss = useIDE((s) => s.dismiss);
  return (
    <div className="fixed bottom-8 right-4 z-40 flex w-96 flex-col gap-2">
      {notices.map((n) => (
        <div
          key={n.id}
          className={`flex gap-2 rounded-md border px-3 py-2 text-sm shadow-lg ${n.kind === "error" ? "border-red-800 bg-red-950 text-red-100" : "border-slate-700 bg-slate-900 text-slate-200"}`}
        >
          <span className="flex-1">{n.text}</span>
          <button className="text-slate-400 hover:text-slate-100" onClick={() => dismiss(n.id)}>×</button>
        </div>
      ))}
    </div>
  );
}
