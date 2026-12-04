import type { Verdict } from "@unpilot/protocol";
import { Fragment, useState } from "react";
import { useIDE } from "../state/ide";

const verdictStyle: Record<string, string> = {
  AC: "bg-emerald-500/15 text-emerald-300",
  WA: "bg-red-500/15 text-red-300",
  TLE: "bg-amber-500/15 text-amber-300",
  MLE: "bg-amber-500/15 text-amber-300",
  RE: "bg-red-500/15 text-red-300",
  CE: "bg-red-500/15 text-red-300",
  OLE: "bg-amber-500/15 text-amber-300",
  KILLED: "bg-slate-500/15 text-slate-300",
};

const verdictName: Record<string, string> = {
  AC: "Accepted", WA: "Wrong answer", TLE: "Time limit", MLE: "Memory limit", RE: "Runtime error",
  CE: "Compile error", OLE: "Output limit", KILLED: "Stopped",
};

function Badge({ v }: { v: Verdict | string }) {
  return <span className={`rounded px-1.5 py-0.5 font-mono text-[11px] font-semibold ${verdictStyle[v] ?? ""}`} title={verdictName[v]}>{v}</span>;
}

/** Test-case runner (ARCHITECTURE.md §5.4): tests/N.in + tests/N.out. */
export function TestsPanel({ visible }: { visible: boolean }) {
  const tests = useIDE((s) => s.tests);
  const runTests = useIDE((s) => s.runTests);
  const addTestCase = useIDE((s) => s.addTestCase);
  const openFile = useIDE((s) => s.openFile);
  useIDE((s) => s.entries); // re-render when files change
  const files = useIDE.getState().testFiles();
  const [input, setInput] = useState("");
  const [expected, setExpected] = useState("");
  const [open, setOpen] = useState<number | null>(null);

  const passed = tests.results?.filter((r) => r.verdict === "AC").length ?? 0;

  return (
    <div className="flex h-full min-h-0 text-sm" style={{ display: visible ? "flex" : "none" }}>
      <div className="min-w-0 flex-1 overflow-auto p-3">
        <div className="mb-3 flex items-center gap-3">
          <button
            className="rounded bg-emerald-600 px-3 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
            disabled={tests.running}
            onClick={() => void runTests()}
          >
            {tests.running ? "Running…" : `Run ${files.length} test${files.length === 1 ? "" : "s"}`}
          </button>
          {tests.results && (
            <span className={passed === tests.results.length ? "text-emerald-300" : "text-red-300"}>
              {passed}/{tests.results.length} passed
              {tests.compileMs ? <span className="text-slate-500"> · compiled in {tests.compileMs} ms</span> : null}
            </span>
          )}
        </div>
        {tests.error && <pre className="mb-3 whitespace-pre-wrap rounded bg-red-950/40 p-2 font-mono text-xs text-red-200">{tests.error}</pre>}
        {files.length === 0 ? (
          <p className="text-slate-500">No test cases yet. Add one on the right, or create <code>tests/1.in</code> and <code>tests/1.out</code>.</p>
        ) : (
          <table className="w-full text-left text-xs">
            <thead className="text-slate-500">
              <tr>
                <th className="py-1 font-normal">Case</th>
                <th className="font-normal">Verdict</th>
                <th className="font-normal">Time</th>
                <th className="font-normal">Memory</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {files.map((t, i) => {
                const r = tests.results?.[i];
                return (
                  <Fragment key={t.inPath}>
                    <tr className="border-t border-slate-800/80">
                      <td className="py-1.5 font-mono">
                        <button className="hover:underline" onClick={() => void openFile(t.inPath)}>
                          {t.name}
                        </button>
                        {!t.outPath && <span className="ml-2 text-amber-400" title="No .out file: any output is accepted">no .out</span>}
                      </td>
                      <td>{r ? <Badge v={r.verdict} /> : <span className="text-slate-600">—</span>}</td>
                      <td className="font-mono text-slate-400">{r ? `${r.wall_ms} ms` : ""}</td>
                      <td className="font-mono text-slate-400">{r ? `${(r.max_rss_kb / 1024).toFixed(1)} MiB` : ""}</td>
                      <td className="text-right">
                        {r && (r.diff || r.stdout || r.stderr) && (
                          <button className="text-slate-400 hover:text-slate-100" onClick={() => setOpen(open === i ? null : i)}>
                            {open === i ? "hide" : "details"}
                          </button>
                        )}
                      </td>
                    </tr>
                    {open === i && r && (
                      <tr>
                        <td colSpan={5} className="pb-2">
                          {r.diff && <pre className="whitespace-pre-wrap rounded bg-slate-900 p-2 font-mono text-[11px] text-amber-200">{r.diff}</pre>}
                          <div className="mt-1 grid grid-cols-2 gap-2">
                            <pre className="max-h-40 overflow-auto rounded bg-slate-900 p-2 font-mono text-[11px]">{r.stdout || "(no stdout)"}</pre>
                            <pre className="max-h-40 overflow-auto rounded bg-slate-900 p-2 font-mono text-[11px] text-red-300">{r.stderr || "(no stderr)"}</pre>
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
      <form
        className="flex w-80 shrink-0 flex-col gap-2 border-l border-slate-800 p-3 text-xs"
        onSubmit={(e) => {
          e.preventDefault();
          void addTestCase(input, expected).then(() => {
            setInput("");
            setExpected("");
          });
        }}
      >
        <span className="font-medium uppercase tracking-wide text-slate-400">New case</span>
        <textarea className="h-20 resize-none rounded border border-slate-700 bg-slate-900 p-2 font-mono outline-none focus:border-emerald-500" placeholder="input" value={input} onChange={(e) => setInput(e.target.value)} spellCheck={false} />
        <textarea className="h-20 resize-none rounded border border-slate-700 bg-slate-900 p-2 font-mono outline-none focus:border-emerald-500" placeholder="expected output" value={expected} onChange={(e) => setExpected(e.target.value)} spellCheck={false} />
        <button className="self-start rounded bg-slate-800 px-3 py-1 hover:bg-slate-700">Add case</button>
        <p className="text-slate-500">Comparison ignores trailing whitespace and trailing blank lines.</p>
      </form>
    </div>
  );
}
