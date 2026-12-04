import type { FSEntry } from "@unpilot/protocol";
import { useMemo, useState } from "react";
import { basename, dirname, joinPath } from "../editor/languages";
import { useIDE } from "../state/ide";

interface Node {
  entry: FSEntry;
  children: Node[];
}

function buildTree(entries: FSEntry[]): Node[] {
  const root: Node[] = [];
  const dirs = new Map<string, Node>();
  const sorted = [...entries].sort((a, b) => a.path.localeCompare(b.path));
  for (const e of sorted) {
    const node: Node = { entry: e, children: [] };
    if (e.dir) dirs.set(e.path, node);
    const parent = dirs.get(dirname(e.path));
    (parent ? parent.children : root).push(node);
  }
  const sort = (ns: Node[]) => {
    ns.sort((a, b) => (a.entry.dir === b.entry.dir ? a.entry.name.localeCompare(b.entry.name) : a.entry.dir ? -1 : 1));
    ns.forEach((n) => sort(n.children));
  };
  sort(root);
  return root;
}

const hidden = new Set([".unpilot"]);

function icon(dir: boolean, open: boolean): string {
  if (dir) return open ? "▾" : "▸";
  return "";
}

function extColor(name: string): string {
  const ext = name.split(".").pop()?.toLowerCase();
  switch (ext) {
    case "py": return "bg-sky-400";
    case "js": case "mjs": case "cjs": return "bg-yellow-300";
    case "ts": return "bg-blue-400";
    case "cpp": case "cc": case "c": case "h": case "hpp": return "bg-indigo-400";
    case "html": return "bg-orange-400";
    case "css": return "bg-pink-400";
    case "md": return "bg-slate-300";
    case "json": return "bg-amber-400";
    case "in": case "out": return "bg-emerald-400";
    default: return "bg-slate-600";
  }
}

type Editing = { kind: "new-file" | "new-folder"; dir: string } | { kind: "rename"; path: string } | null;

export function FileTree() {
  const entries = useIDE((s) => s.entries);
  const active = useIDE((s) => s.active);
  const { openFile, createFile, createFolder, renamePath, deletePath } = useIDE.getState();
  const [expanded, setExpanded] = useState<Record<string, boolean>>({ tests: true });
  const [editing, setEditing] = useState<Editing>(null);
  const [selectedDir, setSelectedDir] = useState("");
  const tree = useMemo(() => buildTree(entries.filter((e) => !hidden.has(e.path.split("/")[0]))), [entries]);

  const submit = (value: string) => {
    const v = value.trim().replace(/^\/+/, "");
    const ed = editing;
    setEditing(null);
    if (!v || !ed) return;
    if (ed.kind === "new-file") void createFile(joinPath(ed.dir, v));
    else if (ed.kind === "new-folder") {
      void createFolder(joinPath(ed.dir, v));
      setExpanded((x) => ({ ...x, [joinPath(ed.dir, v)]: true }));
    } else if (ed.kind === "rename" && v !== basename(ed.path)) void renamePath(ed.path, joinPath(dirname(ed.path), v));
  };

  const input = (initial: string) => (
    <input
      autoFocus
      defaultValue={initial}
      className="w-full rounded border border-emerald-600 bg-slate-900 px-1 py-0 text-[13px] text-slate-100 outline-none"
      onFocus={(e) => {
        const dot = initial.lastIndexOf(".");
        e.currentTarget.setSelectionRange(0, dot > 0 ? dot : initial.length);
      }}
      onKeyDown={(e) => {
        if (e.key === "Enter") submit(e.currentTarget.value);
        if (e.key === "Escape") setEditing(null);
      }}
      onBlur={(e) => submit(e.currentTarget.value)}
    />
  );

  const renderNodes = (nodes: Node[], depth: number) =>
    nodes.map((n) => {
      const e = n.entry;
      const isOpen = !!expanded[e.path];
      const pad = { paddingLeft: 8 + depth * 12 };
      return (
        <div key={e.path}>
          {editing?.kind === "rename" && editing.path === e.path ? (
            <div style={pad} className="py-0.5 pr-2">{input(e.name)}</div>
          ) : (
            <div
              style={pad}
              className={`group flex cursor-pointer items-center gap-1.5 py-[3px] pr-2 text-[13px] ${active === e.path ? "bg-slate-800 text-slate-100" : "text-slate-300 hover:bg-slate-800/60"}`}
              onClick={() => {
                if (e.dir) {
                  setExpanded((x) => ({ ...x, [e.path]: !isOpen }));
                  setSelectedDir(e.path);
                } else {
                  setSelectedDir(dirname(e.path));
                  void openFile(e.path);
                }
              }}
              onDoubleClick={() => setEditing({ kind: "rename", path: e.path })}
            >
              <span className="w-3 text-center text-[10px] text-slate-500">{icon(e.dir, isOpen)}</span>
              {!e.dir && <span className={`h-2 w-2 shrink-0 rounded-sm ${extColor(e.name)}`} />}
              <span className="truncate">{e.name}</span>
              <span className="ml-auto hidden gap-1 text-slate-500 group-hover:flex">
                <button title="Rename" className="hover:text-slate-100" onClick={(ev) => { ev.stopPropagation(); setEditing({ kind: "rename", path: e.path }); }}>✎</button>
                <button
                  title="Delete"
                  className="hover:text-red-400"
                  onClick={(ev) => {
                    ev.stopPropagation();
                    if (confirm(`Delete ${e.path}${e.dir ? " and everything in it" : ""}?`)) void deletePath(e.path);
                  }}
                >
                  🗑
                </button>
              </span>
            </div>
          )}
          {e.dir && isOpen && (
            <>
              {renderNodes(n.children, depth + 1)}
              {editing && editing.kind !== "rename" && editing.dir === e.path && (
                <div style={{ paddingLeft: 8 + (depth + 1) * 12 }} className="py-0.5 pr-2">{input("")}</div>
              )}
            </>
          )}
        </div>
      );
    });

  const startNew = (kind: "new-file" | "new-folder") => {
    const dir = selectedDir;
    if (dir) setExpanded((x) => ({ ...x, [dir]: true }));
    setEditing({ kind, dir });
  };

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center justify-between px-3 py-2 text-[11px] font-semibold uppercase tracking-wider text-slate-500">
        <span>Explorer</span>
        <span className="flex gap-2 text-sm normal-case">
          <button title="New file" className="hover:text-slate-100" onClick={() => startNew("new-file")}>＋</button>
          <button title="New folder" className="hover:text-slate-100" onClick={() => startNew("new-folder")}>▣</button>
          <button title="Refresh" className="hover:text-slate-100" onClick={() => void useIDE.getState().refreshTree()}>⟳</button>
        </span>
      </div>
      <div className="min-h-0 flex-1 overflow-auto pb-4" onClick={(e) => { if (e.target === e.currentTarget) setSelectedDir(""); }}>
        {renderNodes(tree, 0)}
        {editing && editing.kind !== "rename" && editing.dir === "" && <div className="py-0.5 pl-2 pr-2">{input("")}</div>}
      </div>
    </div>
  );
}
