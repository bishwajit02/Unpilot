import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { api, ApiError } from "./api";
import { IDE } from "./ide/IDE";
import { Login } from "./pages/Login";
import { Workspaces } from "./pages/Workspaces";

function useHashRoute(): [string, (r: string) => void] {
  const [route, setRoute] = useState(() => window.location.hash.slice(1) || "/");
  useEffect(() => {
    const on = () => setRoute(window.location.hash.slice(1) || "/");
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  return [route, (r) => (window.location.hash = r)];
}

export function App() {
  const qc = useQueryClient();
  const [route, go] = useHashRoute();
  const me = useQuery({
    queryKey: ["me"],
    queryFn: api.me,
    retry: (n, e) => !(e instanceof ApiError && e.status === 401) && n < 2,
  });

  if (me.isLoading) return <div className="flex h-full items-center justify-center bg-[#0b1120] text-slate-500">Loading…</div>;
  if (!me.data) {
    if (me.error && !(me.error instanceof ApiError && me.error.status === 401)) {
      return (
        <div className="flex h-full flex-col items-center justify-center gap-2 bg-[#0b1120] text-slate-300">
          <p>Can't reach the Unpilot API.</p>
          <p className="text-sm text-slate-500">{(me.error as Error).message}</p>
          <button className="rounded bg-slate-800 px-3 py-1 text-sm" onClick={() => void me.refetch()}>Retry</button>
        </div>
      );
    }
    return <Login onLogin={(u) => qc.setQueryData(["me"], u)} />;
  }

  const m = route.match(/^\/w\/([\w-]+)/);
  if (m) return <IDE workspaceId={m[1]} onExit={() => go("/")} />;
  return (
    <Workspaces
      user={me.data}
      onOpen={(id) => go(`/w/${id}`)}
      onLogout={() => {
        qc.setQueryData(["me"], null);
        qc.clear();
      }}
    />
  );
}
