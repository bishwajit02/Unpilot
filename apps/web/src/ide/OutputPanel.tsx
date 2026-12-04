import { useEffect, useRef, useState } from "react";
import { useIDE } from "../state/ide";
import { output } from "../state/output";
import { createTerminal, registerFileLinks } from "./xterm";

/** Run output, rendered by a read-only xterm so compiler colours work. */
export function OutputPanel({ visible }: { visible: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const fitRef = useRef<() => void>(() => {});
  const openFile = useIDE((s) => s.openFile);
  const run = useIDE((s) => s.run);
  const interactive = useIDE((s) => s.interactive);
  const stdin = useIDE((s) => s.stdin);
  const set = useIDE((s) => s.set);
  const sendStdin = useIDE((s) => s.sendStdin);
  const [line, setLine] = useState("");

  useEffect(() => {
    if (!ref.current) return;
    const { term, fit } = createTerminal({ disableStdin: true, cursorBlink: false, convertEol: true, cursorStyle: "underline" });
    term.open(ref.current);
    registerFileLinks(term, (p, l, c) => void openFile(p, l, c));
    const writer = {
      write: (d: string | Uint8Array) => term.write(d),
      clear: () => term.reset(),
    };
    output.attach(writer);
    const doFit = () => {
      if (ref.current && ref.current.offsetWidth > 0) {
        try {
          fit.fit();
        } catch {
          /* not laid out */
        }
      }
    };
    fitRef.current = doFit;
    const ro = new ResizeObserver(doFit);
    ro.observe(ref.current);
    return () => {
      ro.disconnect();
      output.detach(writer);
      term.dispose();
    };
  }, [openFile]);

  useEffect(() => {
    if (visible) requestAnimationFrame(() => fitRef.current());
  }, [visible]);

  return (
    <div className="flex h-full min-h-0" style={{ display: visible ? "flex" : "none" }}>
      <div className="relative min-w-0 flex-1">
        <div ref={ref} className="absolute inset-0 px-2 pt-1" />
        {!run.running && !run.exit && (
          <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-sm text-slate-500">
            Press <kbd className="mx-1 rounded border border-slate-700 px-1.5 text-xs">Ctrl</kbd>+
            <kbd className="mx-1 rounded border border-slate-700 px-1.5 text-xs">Enter</kbd> to run the open file
          </div>
        )}
      </div>
      <div className="flex w-72 shrink-0 flex-col border-l border-slate-800">
        <div className="flex items-center justify-between border-b border-slate-800 px-3 py-1.5 text-xs text-slate-400">
          <span className="font-medium uppercase tracking-wide">Input</span>
          <label className="flex cursor-pointer items-center gap-1.5" title="Keep stdin open and type into the running program">
            <input type="checkbox" checked={interactive} onChange={(e) => set("interactive", e.target.checked)} />
            interactive
          </label>
        </div>
        {interactive ? (
          <div className="flex flex-1 flex-col gap-2 p-2 text-xs text-slate-400">
            <p>Lines you send go to the program's stdin while it runs.</p>
            <form
              className="flex gap-1"
              onSubmit={(e) => {
                e.preventDefault();
                sendStdin(line + "\n");
                setLine("");
              }}
            >
              <input
                className="min-w-0 flex-1 rounded border border-slate-700 bg-slate-900 px-2 py-1 font-mono text-slate-100 outline-none focus:border-emerald-500"
                value={line}
                disabled={!run.running}
                placeholder={run.running ? "type a line…" : "start a run first"}
                onChange={(e) => setLine(e.target.value)}
              />
              <button className="rounded bg-slate-800 px-2 disabled:opacity-40" disabled={!run.running}>
                Send
              </button>
            </form>
            <button className="self-start rounded bg-slate-800 px-2 py-1 disabled:opacity-40" disabled={!run.running} onClick={() => sendStdin("", true)}>
              Send EOF (Ctrl-D)
            </button>
          </div>
        ) : (
          <textarea
            className="flex-1 resize-none bg-transparent p-2 font-mono text-xs text-slate-100 outline-none placeholder:text-slate-600"
            spellCheck={false}
            placeholder="stdin for the next run…"
            value={stdin}
            onChange={(e) => set("stdin", e.target.value)}
          />
        )}
      </div>
    </div>
  );
}
