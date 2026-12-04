import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type User } from "../api";

export function Workspaces({ user, onOpen, onLogout }: { user: User; onOpen: (id: string) => void; onLogout: () => void }) {
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ["workspaces"], queryFn: api.workspaces });
  const templates = useQuery({ queryKey: ["templates"], queryFn: api.templates, staleTime: Infinity });
  const [name, setName] = useState("");
  const [template, setTemplate] = useState("python");
  const create = useMutation({
    mutationFn: () => api.createWorkspace(name.trim() || `${template}-practice`, template),
    onSuccess: (ws) => {
      void qc.invalidateQueries({ queryKey: ["workspaces"] });
      onOpen(ws.id);
    },
  });
  const remove = useMutation({
    mutationFn: (id: string) => api.deleteWorkspace(id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["workspaces"] }),
  });

  return (
    <div className="h-full overflow-auto bg-[#0b1120] text-slate-200">
      <header className="flex items-center gap-3 border-b border-slate-800 px-6 py-3">
        <img src="/favicon.svg" alt="" className="h-6 w-6" />
        <span className="font-semibold">Unpilot</span>
        <span className="text-xs text-slate-500">zero AI · real terminal</span>
        <div className="flex-1" />
        <span className="text-sm text-slate-400">{user.display_name}</span>
        <button className="text-sm text-slate-400 hover:text-slate-100" onClick={async () => { await api.logout(); onLogout(); }}>
          Sign out
        </button>
      </header>
      <div className="mx-auto max-w-5xl px-6 py-8">
        <section className="mb-10">
          <h2 className="mb-3 text-sm font-semibold uppercase tracking-wider text-slate-400">New workspace</h2>
          <div className="grid grid-cols-2 gap-3 md:grid-cols-3">
            {templates.data?.map((t) => (
              <button
                key={t.id}
                onClick={() => setTemplate(t.id)}
                className={`rounded-lg border p-4 text-left transition ${template === t.id ? "border-emerald-500 bg-emerald-500/10" : "border-slate-800 bg-slate-950 hover:border-slate-600"}`}
              >
                <div className="font-medium text-slate-100">{t.name}</div>
                <div className="mt-1 text-xs text-slate-400">{t.description}</div>
              </button>
            ))}
          </div>
          <form
            className="mt-4 flex gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              create.mutate();
            }}
          >
            <input
              className="flex-1 rounded-md border border-slate-700 bg-slate-900 px-3 py-2 text-sm outline-none focus:border-emerald-500"
              placeholder={`${template}-practice`}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
            <button disabled={create.isPending} className="rounded-md bg-emerald-600 px-4 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-50">
              {create.isPending ? "Creating…" : "Create & open"}
            </button>
          </form>
          {create.error && <p className="mt-2 text-sm text-red-300">{(create.error as Error).message}</p>}
        </section>

        <section>
          <h2 className="mb-3 text-sm font-semibold uppercase tracking-wider text-slate-400">Your workspaces</h2>
          {list.isLoading && <p className="text-sm text-slate-500">Loading…</p>}
          {list.data?.length === 0 && <p className="text-sm text-slate-500">None yet. Pick a template above.</p>}
          <ul className="divide-y divide-slate-800 overflow-hidden rounded-lg border border-slate-800">
            {list.data?.map((w) => (
              <li key={w.id} className="group flex items-center gap-4 bg-slate-950 px-4 py-3 hover:bg-slate-900">
                <button className="flex-1 text-left" onClick={() => onOpen(w.id)}>
                  <div className="font-medium text-slate-100">{w.name}</div>
                  <div className="text-xs text-slate-500">
                    {w.template} · {w.practice_mode} mode · updated {new Date(w.updated_at).toLocaleString()}
                  </div>
                </button>
                <button
                  className="text-xs text-slate-500 opacity-0 hover:text-red-400 group-hover:opacity-100"
                  onClick={() => {
                    if (confirm(`Delete workspace "${w.name}" and all its files?`)) remove.mutate(w.id);
                  }}
                >
                  Delete
                </button>
              </li>
            ))}
          </ul>
        </section>
      </div>
    </div>
  );
}
