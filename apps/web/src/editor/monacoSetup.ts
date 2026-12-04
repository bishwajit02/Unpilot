// Monaco configuration. Unpilot never registers an inline-completion
// (ghost text) provider; completions come only from deterministic sources:
// word-based suggestions, Monaco's built-in TS/JSON/CSS/HTML services and,
// from v0.2, LSP servers in the sandbox (README §Features).
import * as monaco from "monaco-editor";
import EditorWorker from "monaco-editor/esm/vs/editor/editor.worker?worker";
import CssWorker from "monaco-editor/esm/vs/language/css/css.worker?worker";
import HtmlWorker from "monaco-editor/esm/vs/language/html/html.worker?worker";
import JsonWorker from "monaco-editor/esm/vs/language/json/json.worker?worker";
import TsWorker from "monaco-editor/esm/vs/language/typescript/ts.worker?worker";

declare global {
  interface Window {
    MonacoEnvironment?: monaco.Environment;
  }
}

let done = false;

export function setupMonaco(): typeof monaco {
  if (done) return monaco;
  done = true;
  window.MonacoEnvironment = {
    getWorker(_id: string, label: string) {
      switch (label) {
        case "json":
          return new JsonWorker();
        case "css":
        case "scss":
        case "less":
          return new CssWorker();
        case "html":
        case "handlebars":
        case "razor":
          return new HtmlWorker();
        case "typescript":
        case "javascript":
          return new TsWorker();
        default:
          return new EditorWorker();
      }
    },
  };
  // The browser can't see the sandbox's node_modules or @types, so don't
  // flag unresolved imports as errors (real diagnostics come from the LSP in
  // v0.2).
  for (const defaults of [monaco.languages.typescript.typescriptDefaults, monaco.languages.typescript.javascriptDefaults]) {
    defaults.setCompilerOptions({
      target: monaco.languages.typescript.ScriptTarget.ES2020,
      module: monaco.languages.typescript.ModuleKind.ESNext,
      moduleResolution: monaco.languages.typescript.ModuleResolutionKind.NodeJs,
      allowJs: true,
      allowNonTsExtensions: true,
      strict: true,
    });
    defaults.setDiagnosticsOptions({ diagnosticCodesToIgnore: [2307, 2792, 7016] });
  }
  monaco.editor.defineTheme("unpilot-dark", {
    base: "vs-dark",
    inherit: true,
    rules: [],
    colors: {
      "editor.background": "#0b1120",
      "editorGutter.background": "#0b1120",
      "editor.lineHighlightBackground": "#111a2e",
      "minimap.background": "#0b1120",
    },
  });
  return monaco;
}

export const editorOptions: monaco.editor.IStandaloneEditorConstructionOptions = {
  theme: "unpilot-dark",
  automaticLayout: true,
  fontFamily: "'JetBrains Mono', 'Cascadia Code', 'Fira Code', Menlo, Consolas, monospace",
  fontSize: 14,
  fontLigatures: true,
  minimap: { enabled: true, renderCharacters: false },
  scrollBeyondLastLine: false,
  smoothScrolling: true,
  cursorSmoothCaretAnimation: "on",
  renderWhitespace: "selection",
  bracketPairColorization: { enabled: true },
  guides: { bracketPairs: true, indentation: true },
  tabSize: 4,
  // No ghost-text completions of any kind.
  inlineSuggest: { enabled: false },
  suggest: { preview: false, showInlineDetails: true },
  quickSuggestions: { other: true, comments: false, strings: false },
  wordBasedSuggestions: "currentDocument",
  stickyScroll: { enabled: true },
};
