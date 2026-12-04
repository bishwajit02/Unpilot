import { FitAddon } from "@xterm/addon-fit";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebglAddon } from "@xterm/addon-webgl";
import { Terminal, type ILink, type ITerminalOptions } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

export const xtermTheme: ITerminalOptions["theme"] = {
  background: "#0b1120",
  foreground: "#d6deeb",
  cursor: "#34d399",
  selectionBackground: "#1e3a5f",
  black: "#1e293b", red: "#f87171", green: "#34d399", yellow: "#fbbf24",
  blue: "#60a5fa", magenta: "#c084fc", cyan: "#22d3ee", white: "#e2e8f0",
  brightBlack: "#64748b", brightRed: "#fca5a5", brightGreen: "#6ee7b7", brightYellow: "#fde68a",
  brightBlue: "#93c5fd", brightMagenta: "#d8b4fe", brightCyan: "#67e8f9", brightWhite: "#f8fafc",
};

export function createTerminal(opts: ITerminalOptions = {}): { term: Terminal; fit: FitAddon } {
  const term = new Terminal({
    fontFamily: "'JetBrains Mono', 'Cascadia Code', 'Fira Code', Menlo, Consolas, monospace",
    fontSize: 13,
    lineHeight: 1.15,
    cursorBlink: true,
    scrollback: 10_000,
    allowProposedApi: true,
    theme: xtermTheme,
    ...opts,
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  term.loadAddon(new Unicode11Addon());
  term.unicode.activeVersion = "11";
  return { term, fit };
}

/** Call after term.open(): GPU renderer, falling back to DOM if WebGL is unavailable. */
export function enableWebgl(term: Terminal) {
  try {
    const gl = new WebglAddon();
    gl.onContextLoss(() => gl.dispose());
    term.loadAddon(gl);
  } catch {
    /* DOM renderer */
  }
}

// main.cpp:12:5, ./src/app.py:3, /workspace/x.ts:10:2, File "a.py", line 4
const FILE_RE = /(?:\/workspace\/|\.\/)?((?:[\w.-]+\/)*[\w.-]+\.(?:py|pyw|js|mjs|cjs|ts|mts|tsx|jsx|cpp|cc|cxx|c|h|hpp|hh|sh|html|css|json|md)):(\d+)(?::(\d+))?/g;
const PY_RE = /File "(?:\/workspace\/)?([^"]+)", line (\d+)/g;

/** Makes compiler/traceback locations clickable (README §Terminal). */
export function registerFileLinks(term: Terminal, open: (path: string, line: number, col: number) => void) {
  term.registerLinkProvider({
    provideLinks(y, callback) {
      const line = term.buffer.active.getLine(y - 1)?.translateToString(true) ?? "";
      const links: ILink[] = [];
      for (const re of [FILE_RE, PY_RE]) {
        re.lastIndex = 0;
        for (let m = re.exec(line); m; m = re.exec(line)) {
          const [text, path, ln, col] = m;
          if (path.startsWith("/") && !text.startsWith("/workspace/")) continue;
          links.push({
            text,
            range: { start: { x: m.index + 1, y }, end: { x: m.index + text.length, y } },
            activate: () => open(path, Number(ln), Number(col ?? 1)),
            decorations: { underline: true, pointerCursor: true },
          });
        }
      }
      callback(links.length ? links : undefined);
    },
  });
}
