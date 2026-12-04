import { useEffect, useMemo, useState } from "react";
import { useIDE } from "../state/ide";

/** Fuzzy subsequence score: lower is better, -1 = no match. */
export function score(query: string, path: string): number {
  const q = query.toLowerCase();
  const p = path.toLowerCase();
  if (!q) return 0;
  let qi = 0;
  let s = 0;
  let last = -1;
  for (let i = 0; i < p.length && qi < q.length; i++) {
    if (p[i] === q[qi]) {
      s += last === -1 ? i : i - last - 1;
      last = i;
      qi++;
    }
  }
  if (qi < q.length) return -1;
  const base = p.slice(p.lastIndexOf("/") + 1);
  return s + (base.includes(q) ? 0 : 50) + p.length * 0.01;
}

export function QuickOpen() {
  const open = useIDE((s) => s.quickOpen);
  const entries = useIDE((s) => s.entries);
  const set = useIDE((s) => s.set);
  const openFile = useIDE((s) => s.openFile);
  const [q, setQ] = useState("");
  const [sel, setSel] = useState(0);

  useEffect(() => {
    if (open) {
      setQ("");
      setSel(0);
    }
  }, [open]);

  const results = useMemo(
    () =>
      entries
        .filter((e) => !e.dir && !e.path.startsWith(".unpilot/"))
        .map((e) => ({ path: e.path, s: score(q, e.path) }))
        .filter((r) => r.s >= 0)
        .sort((a, b) => a.s - b.s)
        .slice(0, 50),
    [entries, q],
  );

  if (!open) return null;
  const choose = (p?: string) => {
    set("quickOpen", false);
    if (p) void openFile(p);
  };
  return (
    <div className="fixed inset-0 z-50 flex justify-center bg-black/40 pt-24" onMouseDown={() => choose()}>
      <div className="h-fit w-[36rem] overflow-hidden rounded-lg border border-slate-700 bg-slate-900 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <input
          autoFocus
          className="w-full border-b border-slate-700 bg-transparent px-4 py-3 text-sm text-slate-100 outline-none"
          placeholder="Go to file…"
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setSel(0);
          }}
          onKeyDown={(e) => {
            if (e.key === "Escape") choose();
            if (e.key === "ArrowDown") setSel((s) => Math.min(s + 1, results.length - 1));
            if (e.key === "ArrowUp") setSel((s) => Math.max(s - 1, 0));
            if (e.key === "Enter") choose(results[sel]?.path);
          }}
        />
        <ul className="max-h-80 overflow-auto py-1 text-sm">
          {results.map((r, i) => (
            <li
              key={r.path}
              className={`cursor-pointer px-4 py-1.5 font-mono text-[13px] ${i === sel ? "bg-emerald-600/20 text-emerald-200" : "text-slate-300"}`}
              onMouseEnter={() => setSel(i)}
              onClick={() => choose(r.path)}
            >
              {r.path}
            </li>
          ))}
          {results.length === 0 && <li className="px-4 py-2 text-slate-500">No matching files</li>}
        </ul>
      </div>
    </div>
  );
}
