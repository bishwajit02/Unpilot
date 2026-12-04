import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, signInURL, type User } from "../api";

const LABELS: Record<string, string> = { github: "Continue with GitHub", google: "Continue with Google" };

/** Reads and clears ?auth_error=… left by a failed OAuth callback. */
function takeAuthError(): string {
  const params = new URLSearchParams(window.location.search);
  const msg = params.get("auth_error") ?? "";
  if (msg) {
    params.delete("auth_error");
    const q = params.toString();
    window.history.replaceState(null, "", window.location.pathname + (q ? `?${q}` : "") + window.location.hash);
  }
  return msg;
}

export function Login({ onLogin }: { onLogin: (u: User) => void }) {
  const [name, setName] = useState("");
  const [error, setError] = useState(takeAuthError);
  const [busy, setBusy] = useState(false);
  const providers = useQuery({ queryKey: ["auth-providers"], queryFn: api.providers });
  const list = providers.data?.providers ?? [];
  const dev = providers.data?.dev ?? false;

  return (
    <div className="flex h-full items-center justify-center bg-[#0b1120]">
      <div className="w-96 rounded-xl border border-slate-800 bg-slate-950 p-8 shadow-2xl">
        <div className="mb-6 flex items-center gap-3">
          <img src="/favicon.svg" alt="" className="h-9 w-9" />
          <div>
            <h1 className="text-lg font-semibold text-slate-100">Unpilot</h1>
            <p className="text-xs text-slate-400">A web IDE with zero AI.</p>
          </div>
        </div>

        {error && <p className="mb-4 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">{error}</p>}
        {providers.isLoading && <p className="text-sm text-slate-500">Loading…</p>}

        <div className="flex flex-col gap-2">
          {list.map((p) => (
            <a
              key={p}
              href={signInURL(p)}
              className="w-full rounded-md border border-slate-700 bg-slate-900 py-2 text-center text-sm font-medium text-slate-100 hover:border-emerald-500"
            >
              {LABELS[p] ?? p}
            </a>
          ))}
        </div>

        {dev && (
          <form
            className={list.length ? "mt-6 border-t border-slate-800 pt-6" : ""}
            onSubmit={async (e) => {
              e.preventDefault();
              setBusy(true);
              setError("");
              try {
                onLogin(await api.devLogin(name || "dev"));
              } catch (err) {
                setError((err as Error).message);
              } finally {
                setBusy(false);
              }
            }}
          >
            <label className="mb-1 block text-xs text-slate-400">Name</label>
            <input
              autoFocus={!list.length}
              className="mb-4 w-full rounded-md border border-slate-700 bg-slate-900 px-3 py-2 text-sm text-slate-100 outline-none focus:border-emerald-500"
              placeholder="dev"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
            <button disabled={busy} className="w-full rounded-md bg-emerald-600 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-50">
              {busy ? "Signing in…" : "Sign in (dev)"}
            </button>
            <p className="mt-3 text-center text-[11px] text-slate-500">Development login: no password. Never enabled in production.</p>
          </form>
        )}

        {!providers.isLoading && !dev && !list.length && (
          <p className="text-sm text-slate-400">No sign-in method is configured on this server.</p>
        )}
      </div>
    </div>
  );
}
