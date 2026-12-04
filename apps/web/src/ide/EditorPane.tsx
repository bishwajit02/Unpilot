import * as monaco from "monaco-editor";
import { useEffect, useRef } from "react";
import { basename, isPreviewable, isRunnable } from "../editor/languages";
import { editorOptions, setupMonaco } from "../editor/monacoSetup";
import { pendingReveal, useIDE } from "../state/ide";
import { Preview } from "./Preview";

export function EditorPane() {
  const tabs = useIDE((s) => s.tabs);
  const active = useIDE((s) => s.active);
  const dirty = useIDE((s) => s.dirty);
  const preview = useIDE((s) => s.preview);
  const set = useIDE((s) => s.set);
  const setActive = useIDE((s) => s.setActive);
  const closeTab = useIDE((s) => s.closeTab);
  const previewKind = active ? isPreviewable(active) : null;

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-9 shrink-0 items-stretch overflow-x-auto border-b border-slate-800 bg-slate-950 text-[13px]">
        {tabs.map((t) => (
          <div
            key={t}
            title={t}
            onMouseDown={(e) => {
              if (e.button === 1) {
                e.preventDefault();
                closeTab(t);
              }
            }}
            className={`group flex cursor-pointer items-center gap-2 border-r border-slate-800 px-3 ${t === active ? "bg-[#0b1120] text-slate-100" : "text-slate-400 hover:text-slate-200"}`}
            onClick={() => setActive(t)}
          >
            <span>{basename(t)}</span>
            <button
              className={`w-4 text-center ${dirty[t] ? "text-slate-300" : "opacity-0 group-hover:opacity-100"}`}
              title={dirty[t] ? "Unsaved changes (autosaving)" : "Close"}
              onClick={(e) => {
                e.stopPropagation();
                closeTab(t);
              }}
            >
              {dirty[t] ? "●" : "×"}
            </button>
          </div>
        ))}
        <div className="flex-1" />
        {previewKind && (
          <button
            className={`m-1 rounded px-2 text-xs ${preview ? "bg-emerald-600/20 text-emerald-300" : "text-slate-400 hover:bg-slate-800"}`}
            onClick={() => set("preview", !preview)}
            title="Toggle preview"
          >
            {preview ? "Code" : "Preview"}
          </button>
        )}
      </div>
      <div className="relative min-h-0 flex-1">
        <MonacoHost />
        {preview && active && previewKind && (
          <div className="absolute inset-0 bg-white">
            <Preview path={active} kind={previewKind} />
          </div>
        )}
        {!active && (
          <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-[#0b1120] text-sm text-slate-500">
            <p>No file open.</p>
            <p>
              <kbd className="rounded border border-slate-700 px-1.5 text-xs">Ctrl</kbd>+<kbd className="rounded border border-slate-700 px-1.5 text-xs">P</kbd> to open a file
            </p>
          </div>
        )}
      </div>
    </div>
  );
}

function MonacoHost() {
  const ref = useRef<HTMLDivElement>(null);
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const active = useIDE((s) => s.active);
  const docs = useIDE((s) => s.docs);
  const viewStates = useRef(new Map<string, monaco.editor.ICodeEditorViewState | null>());
  const shown = useRef<string | null>(null);

  useEffect(() => {
    setupMonaco();
    const editor = monaco.editor.create(ref.current!, { ...editorOptions, model: null });
    editorRef.current = editor;
    editor.addAction({
      id: "unpilot.run",
      label: "Run File",
      keybindings: [monaco.KeyMod.CtrlCmd | monaco.KeyCode.Enter],
      run: () => void useIDE.getState().runActive(),
    });
    editor.addAction({
      id: "unpilot.save",
      label: "Save",
      keybindings: [monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS],
      run: () => {
        const p = useIDE.getState().active;
        if (p) void useIDE.getState().docs?.save(p);
      },
    });
    editor.addAction({
      id: "unpilot.quickOpen",
      label: "Go to File…",
      keybindings: [monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyP],
      run: () => useIDE.getState().set("quickOpen", true),
    });
    editor.addAction({
      id: "unpilot.runTests",
      label: "Run Tests",
      keybindings: [monaco.KeyMod.CtrlCmd | monaco.KeyMod.Shift | monaco.KeyCode.Enter],
      run: () => void useIDE.getState().runTests(),
    });
    return () => editor.dispose();
  }, []);

  useEffect(() => {
    const editor = editorRef.current;
    if (!editor) return;
    if (shown.current) viewStates.current.set(shown.current, editor.saveViewState());
    if (!active || !docs) {
      editor.setModel(null);
      shown.current = null;
      return;
    }
    const model = docs.get(active);
    if (!model) return;
    editor.setModel(model);
    editor.updateOptions({ tabSize: /\.(js|mjs|cjs|ts|tsx|jsx|json|html|css|md|ya?ml)$/.test(active) ? 2 : 4 });
    const vs = viewStates.current.get(active);
    if (vs) editor.restoreViewState(vs);
    const reveal = pendingReveal.get(active);
    if (reveal) {
      pendingReveal.delete(active);
      editor.revealLineInCenter(reveal.line);
      editor.setPosition({ lineNumber: reveal.line, column: reveal.col });
    }
    shown.current = active;
    editor.focus();
  }, [active, docs]);

  // Reveal requests for a file that is already active.
  useEffect(
    () =>
      useIDE.subscribe((s, prev) => {
        if (s.active && s.active === prev.active && pendingReveal.has(s.active)) {
          const r = pendingReveal.get(s.active)!;
          pendingReveal.delete(s.active);
          editorRef.current?.revealLineInCenter(r.line);
          editorRef.current?.setPosition({ lineNumber: r.line, column: r.col });
          editorRef.current?.focus();
        }
      }),
    [],
  );

  return <div ref={ref} className="absolute inset-0" data-runnable={active ? isRunnable(active) : false} />;
}
