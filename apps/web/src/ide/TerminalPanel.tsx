import { Msg, payloadBytes, type Frame } from "@unpilot/protocol";
import { useEffect, useRef, useState } from "react";
import { useIDE } from "../state/ide";
import { createTerminal, enableWebgl, registerFileLinks } from "./xterm";

const ACK_EVERY_BYTES = 64 << 10;

interface Saved {
  key: number;
  termId?: string;
}

function storageKey(ws: string) {
  return `unpilot.terms.${ws}`;
}

function loadSaved(ws: string): Saved[] {
  try {
    const v = JSON.parse(sessionStorage.getItem(storageKey(ws)) ?? "[]") as Saved[];
    return v.length ? v : [{ key: 1 }];
  } catch {
    return [{ key: 1 }];
  }
}

/** Terminal tabs. PTYs live in the agent, so reloading the page re-attaches. */
export function TerminalPanel({ visible }: { visible: boolean }) {
  const ws = useIDE((s) => s.workspace?.id ?? "");
  const [tabs, setTabs] = useState<Saved[]>(() => loadSaved(ws));
  const [active, setActive] = useState(tabs[0]?.key ?? 1);

  useEffect(() => {
    sessionStorage.setItem(storageKey(ws), JSON.stringify(tabs));
  }, [ws, tabs]);

  const add = () => {
    const key = Math.max(0, ...tabs.map((t) => t.key)) + 1;
    setTabs([...tabs, { key }]);
    setActive(key);
  };
  const remove = (key: number) => {
    // Only an explicit close kills the shell; unmounting (navigation,
    // reloads) leaves it running in the agent for re-attach.
    const termId = tabs.find((t) => t.key === key)?.termId;
    const s = useIDE.getState().socket;
    if (termId && s) {
      const ch = s.openChannel(() => {});
      s.send(ch, Msg.TermClose, { term_id: termId });
      s.closeChannel(ch);
    }
    const next = tabs.filter((t) => t.key !== key);
    setTabs(next.length ? next : [{ key: key + 1 }]);
    if (active === key) setActive(next[0]?.key ?? key + 1);
  };
  const setTermId = (key: number, termId: string | undefined) =>
    setTabs((ts) => ts.map((t) => (t.key === key ? { ...t, termId } : t)));

  return (
    <div className="flex h-full flex-col" style={{ display: visible ? "flex" : "none" }}>
      <div className="flex items-center gap-1 border-b border-slate-800 px-2 py-1 text-xs">
        {tabs.map((t, i) => (
          <div
            key={t.key}
            className={`group flex items-center gap-1 rounded px-2 py-0.5 ${t.key === active ? "bg-slate-800 text-slate-100" : "text-slate-400 hover:text-slate-200"}`}
          >
            <button onClick={() => setActive(t.key)}>bash {i + 1}</button>
            <button className="opacity-0 group-hover:opacity-100" title="Kill terminal" onClick={() => remove(t.key)}>
              ×
            </button>
          </div>
        ))}
        <button className="rounded px-2 py-0.5 text-slate-400 hover:bg-slate-800 hover:text-slate-100" title="New terminal" onClick={add}>
          +
        </button>
      </div>
      <div className="relative min-h-0 flex-1">
        {tabs.map((t) => (
          <TermView key={t.key} saved={t} visible={visible && t.key === active} onTermId={(id) => setTermId(t.key, id)} />
        ))}
      </div>
    </div>
  );
}

function TermView({ saved, visible, onTermId }: { saved: Saved; visible: boolean; onTermId: (id: string | undefined) => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const socket = useIDE((s) => s.socket);
  const openFile = useIDE((s) => s.openFile);
  const fitRef = useRef<(() => void) | null>(null);
  const termIdRef = useRef(saved.termId);

  useEffect(() => {
    if (!socket || !ref.current) return;
    const { term, fit } = createTerminal();
    term.open(ref.current);
    enableWebgl(term);
    registerFileLinks(term, (p, l, c) => void openFile(p, l, c));

    let channel = -1;
    let lastSeq = 0;
    let unacked = 0;
    let exited = false;
    let disposed = false;

    const onFrame = (f: Frame) => {
      switch (f.type) {
        case Msg.TermOpened: {
          const id = (f.payload as { term_id: string }).term_id;
          termIdRef.current = id;
          onTermId(id);
          break;
        }
        case Msg.TermOut: {
          const b = payloadBytes(f.payload);
          const seq = f.seq;
          term.write(b, () => {
            lastSeq = seq;
            unacked += b.length;
            if (unacked >= ACK_EVERY_BYTES) {
              unacked = 0;
              socket.send(channel, Msg.TermAck, { seq });
            }
          });
          break;
        }
        case Msg.TermExit: {
          exited = true;
          const code = (f.payload as { code: number }).code;
          term.write(`\r\n\x1b[2m[process exited with code ${code} — press Enter for a new shell]\x1b[0m\r\n`);
          termIdRef.current = undefined;
          onTermId(undefined);
          break;
        }
        case Msg.Error: {
          const e = f.payload as { code: string; message: string };
          if (e.code === "no_such_term") {
            // The sandbox restarted; start fresh.
            termIdRef.current = undefined;
            onTermId(undefined);
            start(true);
          } else {
            term.write(`\r\n\x1b[31m${e.message}\x1b[0m\r\n`);
          }
          break;
        }
      }
    };

    const start = (fresh: boolean) => {
      if (channel >= 0) socket.closeChannel(channel);
      channel = socket.openChannel(onFrame);
      exited = false;
      const size = { cols: term.cols, rows: term.rows };
      if (!fresh && termIdRef.current) {
        socket.send(channel, Msg.TermAttach, { term_id: termIdRef.current, last_seq: lastSeq, ...size });
      } else {
        if (fresh) term.reset();
        lastSeq = 0;
        socket.send(channel, Msg.TermOpen, size);
      }
    };

    const offOpen = socket.onOpen(() => {
      if (!disposed) start(false);
    });

    const enc = new TextEncoder();
    term.onData((d) => {
      if (exited && d === "\r") {
        start(true);
        return;
      }
      socket.send(channel, Msg.TermIn, enc.encode(d));
    });
    term.onBinary((d) => {
      const b = new Uint8Array(d.length);
      for (let i = 0; i < d.length; i++) b[i] = d.charCodeAt(i) & 0xff;
      socket.send(channel, Msg.TermIn, b);
    });
    term.onResize(({ cols, rows }) => socket.send(channel, Msg.TermResize, { cols, rows }));

    const doFit = () => {
      if (ref.current && ref.current.offsetWidth > 0) {
        try {
          fit.fit();
        } catch {
          /* not laid out yet */
        }
      }
    };
    fitRef.current = doFit;
    const ro = new ResizeObserver(doFit);
    ro.observe(ref.current);
    doFit();

    return () => {
      disposed = true;
      offOpen();
      ro.disconnect();
      socket.closeChannel(channel);
      term.dispose();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [socket]);

  useEffect(() => {
    if (visible) requestAnimationFrame(() => fitRef.current?.());
  }, [visible]);

  return <div ref={ref} className="absolute inset-0 px-2 pt-1" style={{ visibility: visible ? "visible" : "hidden" }} />;
}
