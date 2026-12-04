// Open documents: one Monaco model per file, kept in sync with the sandbox.
// Edits are saved continuously (debounced) so Run only has to flush the
// dirty tail (ARCHITECTURE.md §5.3).
import * as monaco from "monaco-editor";
import type { FsClient } from "../session/fs";
import { languageOf } from "./languages";

const SAVE_DELAY_MS = 400;
const OWN_WRITE_GRACE_MS = 1500;

interface Doc {
  path: string;
  model: monaco.editor.ITextModel;
  savedVersion: number;
  saving: Promise<void> | null;
  timer: ReturnType<typeof setTimeout> | null;
  lastWrite: number;
  sub: monaco.IDisposable;
}

export type DirtyListener = (path: string, dirty: boolean) => void;
export type ErrorListener = (message: string) => void;

export function uriFor(path: string): monaco.Uri {
  return monaco.Uri.from({ scheme: "file", path: "/workspace/" + path });
}

export function pathFor(uri: monaco.Uri): string | null {
  return uri.scheme === "file" && uri.path.startsWith("/workspace/") ? uri.path.slice("/workspace/".length) : null;
}

export class Documents {
  private docs = new Map<string, Doc>();
  private loading = new Map<string, Promise<monaco.editor.ITextModel>>();

  constructor(
    private fs: FsClient,
    private onDirty: DirtyListener,
    private onError: ErrorListener,
  ) {}

  get(path: string): monaco.editor.ITextModel | undefined {
    return this.docs.get(path)?.model;
  }

  isDirty(path: string): boolean {
    const d = this.docs.get(path);
    return !!d && d.model.getAlternativeVersionId() !== d.savedVersion;
  }

  async open(path: string): Promise<monaco.editor.ITextModel> {
    const existing = this.docs.get(path);
    if (existing) return existing.model;
    const inflight = this.loading.get(path);
    if (inflight) return inflight;
    const p = (async () => {
      const content = await this.fs.read(path);
      const uri = uriFor(path);
      const model = monaco.editor.getModel(uri) ?? monaco.editor.createModel(content, languageOf(path), uri);
      if (model.getValue() !== content) model.setValue(content);
      const doc: Doc = {
        path, model,
        savedVersion: model.getAlternativeVersionId(),
        saving: null, timer: null, lastWrite: 0,
        sub: model.onDidChangeContent(() => this.changed(doc)),
      };
      this.docs.set(path, doc);
      return model;
    })();
    this.loading.set(path, p);
    try {
      return await p;
    } finally {
      this.loading.delete(path);
    }
  }

  private changed(doc: Doc) {
    this.onDirty(doc.path, this.isDirty(doc.path));
    if (doc.timer) clearTimeout(doc.timer);
    doc.timer = setTimeout(() => void this.save(doc.path), SAVE_DELAY_MS);
  }

  async save(path: string): Promise<void> {
    const doc = this.docs.get(path);
    if (!doc) return;
    if (doc.timer) {
      clearTimeout(doc.timer);
      doc.timer = null;
    }
    if (doc.saving) await doc.saving;
    if (!this.isDirty(path)) return;
    const version = doc.model.getAlternativeVersionId();
    const content = doc.model.getValue();
    doc.lastWrite = Date.now();
    doc.saving = this.fs
      .write(path, content)
      .then(() => {
        doc.savedVersion = version;
        this.onDirty(path, this.isDirty(path));
      })
      .catch((e: Error) => this.onError(`Could not save ${path}: ${e.message}`))
      .finally(() => {
        doc.saving = null;
      });
    await doc.saving;
  }

  /** Saves every dirty document (before Run). */
  async flushAll(): Promise<void> {
    await Promise.all([...this.docs.keys()].map((p) => this.save(p)));
  }

  /** The file changed in the sandbox (terminal, git, generator…). */
  async externalChange(path: string, kind: string): Promise<void> {
    const doc = this.docs.get(path);
    if (!doc) return;
    if (kind === "remove") return; // keep the buffer; the user may save it again
    if (Date.now() - doc.lastWrite < OWN_WRITE_GRACE_MS) return; // echo of our own save
    if (this.isDirty(path)) {
      this.onError(`${path} changed on disk while you have unsaved edits; your version will overwrite it on save.`);
      return;
    }
    let content: string;
    try {
      content = await this.fs.read(path);
    } catch {
      return;
    }
    if (content === doc.model.getValue()) return;
    // Replace through an edit (not setValue) so undo history survives.
    doc.model.pushEditOperations([], [{ range: doc.model.getFullModelRange(), text: content }], () => null);
    doc.savedVersion = doc.model.getAlternativeVersionId();
    this.onDirty(path, false);
  }

  /** Re-keys open documents after a rename of a file or directory. */
  renamed(from: string, to: string): string[] {
    const moved: string[] = [];
    for (const [p, doc] of [...this.docs]) {
      if (p !== from && !p.startsWith(from + "/")) continue;
      const np = to + p.slice(from.length);
      const value = doc.model.getValue();
      const dirty = this.isDirty(p);
      this.close(p);
      const model = monaco.editor.createModel(value, languageOf(np), uriFor(np));
      const nd: Doc = {
        path: np, model, savedVersion: dirty ? -1 : model.getAlternativeVersionId(),
        saving: null, timer: null, lastWrite: 0, sub: model.onDidChangeContent(() => this.changed(nd)),
      };
      this.docs.set(np, nd);
      if (dirty) this.changed(nd); // unsaved edits follow the file to its new path
      moved.push(np);
    }
    return moved;
  }

  close(path: string) {
    const doc = this.docs.get(path);
    if (!doc) return;
    if (doc.timer) clearTimeout(doc.timer);
    doc.sub.dispose();
    doc.model.dispose();
    this.docs.delete(path);
  }

  disposeAll() {
    for (const p of [...this.docs.keys()]) this.close(p);
  }
}
