import MarkdownIt from "markdown-it";
import { useEffect, useMemo, useState } from "react";
import { dirname, joinPath } from "../editor/languages";
import { useIDE } from "../state/ide";

// Raw HTML in Markdown is disabled: README previews can't run script.
const md = new MarkdownIt({ html: false, linkify: true, typographer: true });

/**
 * HTML preview runs in an iframe with sandbox="allow-scripts" and no
 * allow-same-origin, so the page gets an opaque origin: it can't read IDE
 * cookies, storage or the session socket (§6.3). Port-forwarded previews on
 * the separate *.preview origin arrive with v0.2.
 */
export function Preview({ path, kind }: { path: string; kind: "html" | "markdown" }) {
  const docs = useIDE((s) => s.docs);
  const fs = useIDE((s) => s.fs);
  const dirty = useIDE((s) => s.dirty);
  const entries = useIDE((s) => s.entries);
  const [html, setHtml] = useState("");
  const [tick, setTick] = useState(0);

  // Live reload: re-render shortly after edits to this file or its assets.
  useEffect(() => {
    const model = docs?.get(path);
    if (!model) return;
    let t: ReturnType<typeof setTimeout>;
    const sub = model.onDidChangeContent(() => {
      clearTimeout(t);
      t = setTimeout(() => setTick((n) => n + 1), 150);
    });
    return () => {
      clearTimeout(t);
      sub.dispose();
    };
  }, [docs, path]);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      const src = docs?.get(path)?.getValue() ?? "";
      const out = kind === "markdown" ? markdownPage(md.render(src)) : await inlineAssets(src, dirname(path), async (p) => {
        const open = docs?.get(p);
        return open ? open.getValue() : ((await fs?.read(p).catch(() => null)) ?? null);
      });
      if (!cancelled) setHtml(out);
    })();
    return () => {
      cancelled = true;
    };
  }, [path, kind, tick, docs, fs, dirty, entries]);

  const srcDoc = useMemo(() => html, [html]);
  return <iframe title="Preview" className="h-full w-full border-0 bg-white" sandbox="allow-scripts allow-modals allow-forms" srcDoc={srcDoc} />;
}

function markdownPage(body: string): string {
  return `<!doctype html><html><head><meta charset="utf-8"><style>
body{font:16px/1.6 system-ui,sans-serif;max-width:52rem;margin:2rem auto;padding:0 1.5rem;color:#1f2328}
pre,code{font-family:ui-monospace,Menlo,Consolas,monospace;font-size:.9em}
pre{background:#f6f8fa;padding:1rem;border-radius:6px;overflow:auto}
code{background:#f6f8fa;padding:.15em .35em;border-radius:4px}pre code{background:none;padding:0}
table{border-collapse:collapse}td,th{border:1px solid #d0d7de;padding:.35rem .7rem}
blockquote{margin:0;padding:0 1rem;color:#59636e;border-left:.25em solid #d0d7de}
h1,h2{border-bottom:1px solid #d8dee4;padding-bottom:.3em}img{max-width:100%}
</style></head><body>${body}</body></html>`;
}

/** Inlines local <link rel=stylesheet> and <script src> so the srcdoc page is self-contained. */
async function inlineAssets(src: string, dir: string, read: (p: string) => Promise<string | null>): Promise<string> {
  const doc = new DOMParser().parseFromString(src, "text/html");
  const isLocal = (u: string | null) => !!u && !/^(?:[a-z]+:)?\/\//i.test(u) && !u.startsWith("data:");
  const resolve = (u: string) => {
    const parts = joinPath(dir, u.replace(/^\.\//, "")).split("/");
    const out: string[] = [];
    for (const p of parts) {
      if (p === "..") out.pop();
      else if (p && p !== ".") out.push(p);
    }
    return out.join("/");
  };
  for (const link of [...doc.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')]) {
    const href = link.getAttribute("href");
    if (!isLocal(href)) continue;
    const css = await read(resolve(href!));
    if (css == null) continue;
    const style = doc.createElement("style");
    style.textContent = css;
    link.replaceWith(style);
  }
  for (const script of [...doc.querySelectorAll<HTMLScriptElement>("script[src]")]) {
    const s = script.getAttribute("src");
    if (!isLocal(s)) continue;
    const js = await read(resolve(s!));
    if (js == null) continue;
    const inline = doc.createElement("script");
    if (script.type) inline.type = script.type;
    inline.textContent = js;
    script.replaceWith(inline);
  }
  return "<!doctype html>\n" + doc.documentElement.outerHTML;
}
