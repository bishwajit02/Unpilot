const byExt: Record<string, string> = {
  py: "python", pyw: "python", pyi: "python",
  js: "javascript", mjs: "javascript", cjs: "javascript", jsx: "javascript",
  ts: "typescript", mts: "typescript", cts: "typescript", tsx: "typescript",
  cpp: "cpp", cc: "cpp", cxx: "cpp", "c++": "cpp", hpp: "cpp", hh: "cpp", hxx: "cpp", h: "cpp", ipp: "cpp", inl: "cpp",
  c: "c",
  html: "html", htm: "html",
  css: "css", scss: "scss", less: "less",
  json: "json", jsonc: "json",
  md: "markdown", markdown: "markdown",
  rst: "restructuredtext",
  sh: "shell", bash: "shell", zsh: "shell",
  yml: "yaml", yaml: "yaml",
  toml: "ini", ini: "ini", cfg: "ini",
  xml: "xml", svg: "xml",
  sql: "sql",
  dockerfile: "dockerfile",
  makefile: "makefile",
};

const byName: Record<string, string> = {
  Dockerfile: "dockerfile",
  Makefile: "makefile",
  CMakeLists: "plaintext",
  ".bashrc": "shell",
  ".zshrc": "shell",
};

export function languageOf(path: string): string {
  const name = path.split("/").pop() ?? path;
  if (byName[name]) return byName[name];
  const dot = name.lastIndexOf(".");
  if (dot <= 0) return "plaintext";
  return byExt[name.slice(dot + 1).toLowerCase()] ?? "plaintext";
}

/** Files the Run button can execute (mirrors agent/internal/runner/plan.go). */
export function isRunnable(path: string): boolean {
  return /\.(py|pyw|js|mjs|cjs|ts|mts|cts|cpp|cc|cxx|c\+\+|c|sh|bash)$/i.test(path);
}

export function isPreviewable(path: string): "html" | "markdown" | null {
  if (/\.html?$/i.test(path)) return "html";
  if (/\.(md|markdown)$/i.test(path)) return "markdown";
  return null;
}

export function basename(path: string): string {
  return path.split("/").pop() ?? path;
}

export function dirname(path: string): string {
  const i = path.lastIndexOf("/");
  return i < 0 ? "" : path.slice(0, i);
}

export function joinPath(dir: string, name: string): string {
  return dir ? `${dir}/${name}` : name;
}
