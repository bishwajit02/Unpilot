// REST client for services/internal/api. All calls go through the dev
// proxy (/api) or the same origin in production.
export interface User {
  id: string;
  email: string;
  display_name: string;
}

export type PracticeMode = "normal" | "focus" | "interview";

export interface Workspace {
  id: string;
  name: string;
  template: string;
  language_hint: string;
  practice_mode: PracticeMode;
  paste_policy: string;
  created_at: string;
  updated_at: string;
}

export interface Template {
  id: string;
  name: string;
  description: string;
  language: string;
  entry: string;
}

export interface SessionTicket {
  session_id: string;
  sandbox_id: string;
  runtime: string;
  gateway_url: string;
  token: string;
  expires_at: string;
  workspace: Workspace;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}

const BASE = "/api";

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(BASE + path, {
    method,
    credentials: "same-origin",
    headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    /* non-JSON error page */
  }
  if (!res.ok) {
    const msg = (data as { error?: string } | null)?.error ?? (text || res.statusText);
    throw new ApiError(res.status, msg);
  }
  return data as T;
}

export interface AuthProviders {
  providers: ("github" | "google")[];
  dev: boolean;
}

/** Full-page navigation target that starts an OAuth sign-in. */
export const signInURL = (provider: string) => `${BASE}/auth/${encodeURIComponent(provider)}/start`;

export const api = {
  me: () => call<User>("GET", "/me"),
  providers: () => call<AuthProviders>("GET", "/auth/providers"),
  devLogin: (name: string) => call<User>("POST", "/auth/dev", { name }),
  logout: () => call<void>("POST", "/auth/logout"),
  templates: () => call<Template[]>("GET", "/templates"),
  workspaces: () => call<Workspace[]>("GET", "/workspaces"),
  workspace: (id: string) => call<Workspace>("GET", `/workspaces/${encodeURIComponent(id)}`),
  createWorkspace: (name: string, template: string) => call<Workspace>("POST", "/workspaces", { name, template }),
  updateWorkspace: (id: string, patch: Partial<Pick<Workspace, "name" | "practice_mode" | "paste_policy">>) =>
    call<Workspace>("PATCH", `/workspaces/${encodeURIComponent(id)}`, patch),
  deleteWorkspace: (id: string) => call<void>("DELETE", `/workspaces/${encodeURIComponent(id)}`),
  createSession: (id: string) => call<SessionTicket>("POST", `/workspaces/${encodeURIComponent(id)}/sessions`),
};
