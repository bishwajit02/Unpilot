// Package api is the REST/JSON service for everything that is not a live
// stream (ARCHITECTURE.md §3.2).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/unpilot/unpilot/services/internal/orchestrator"
	"github.com/unpilot/unpilot/services/internal/store"
	"github.com/unpilot/unpilot/services/internal/token"
)

const (
	cookieName = "unpilot_session"
	sessionTTL = 14 * 24 * time.Hour
	maxBody    = 64 << 10
)

type Config struct {
	PublicURL          string // e.g. http://localhost:5173 — used for Origin checks, OAuth redirects and the cookie Secure flag
	GatewayURL         string // URL (absolute, or path relative to PublicURL) of the gateway /session endpoint
	DevLogin           bool   // enable POST /auth/dev (local development only)
	PastePolicyDefault string

	OAuth        map[string]OAuthProvider // "github", "google"; providers without credentials are off
	AllowedUsers []string                 // UNPILOT_ALLOWED_USERS; empty = anyone with a verified account

	MaxWorkspacesPerUser int // 0 = unlimited
	SessionsPerHour      int // session starts per user per hour; 0 = unlimited
}

type API struct {
	cfg    Config
	store  store.Store
	orch   orchestrator.Acquirer
	signer *token.Signer
	log    *slog.Logger

	sessionLimit *limiter
}

func New(cfg Config, st store.Store, orch orchestrator.Acquirer, signer *token.Signer, log *slog.Logger) *API {
	if cfg.PastePolicyDefault == "" {
		cfg.PastePolicyDefault = "log"
	}
	return &API{cfg: cfg, store: st, orch: orch, signer: signer, log: log,
		sessionLimit: newLimiter(cfg.SessionsPerHour, time.Hour)}
}

type Template struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Language    string `json:"language"`
	Entry       string `json:"entry"`
}

// Templates must match images/base/rootfs/usr/share/unpilot/templates.
var Templates = []Template{
	{ID: "python", Name: "Python script", Description: "A single main.py with a venv-ready layout", Language: "python", Entry: "main.py"},
	{ID: "node", Name: "Node CLI", Description: "JavaScript (ESM) entry point with package.json", Language: "javascript", Entry: "index.js"},
	{ID: "typescript", Name: "TypeScript", Description: "TypeScript run with tsx", Language: "typescript", Entry: "main.ts"},
	{ID: "cpp", Name: "C++ single-file", Description: "C++20 main.cpp with test cases — competitive-programming style", Language: "cpp", Entry: "main.cpp"},
	{ID: "web", Name: "Static site", Description: "HTML + CSS + JS with live preview", Language: "html", Entry: "index.html"},
	{ID: "blank", Name: "Blank", Description: "An empty workspace", Language: "", Entry: ""},
}

func templateByID(id string) (Template, bool) {
	for _, t := range Templates {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/dev", a.devLogin)
	mux.HandleFunc("GET /auth/providers", a.providers)
	mux.HandleFunc("GET /auth/{provider}/start", a.oauthStart)
	mux.HandleFunc("GET /auth/{provider}/callback", a.oauthCallback)
	mux.HandleFunc("POST /auth/logout", a.logout)
	mux.HandleFunc("GET /me", a.authed(a.me))
	mux.HandleFunc("GET /templates", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, Templates) })
	mux.HandleFunc("GET /workspaces", a.authed(a.listWorkspaces))
	mux.HandleFunc("POST /workspaces", a.authed(a.createWorkspace))
	mux.HandleFunc("GET /workspaces/{id}", a.authed(a.getWorkspace))
	mux.HandleFunc("PATCH /workspaces/{id}", a.authed(a.patchWorkspace))
	mux.HandleFunc("DELETE /workspaces/{id}", a.authed(a.deleteWorkspace))
	mux.HandleFunc("POST /workspaces/{id}/sessions", a.authed(a.createSession))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	return a.guard(mux)
}

// guard applies CSRF defence for cookie-authenticated mutations: the
// Origin must be ours and bodies must be JSON (SameSite=Strict does most of
// the work; this covers older browsers and same-site subdomains such as
// previews).
func (a *API) guard(next http.Handler) http.Handler {
	pub, _ := url.Parse(a.cfg.PublicURL)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" && pub != nil && !strings.EqualFold(o, pub.Scheme+"://"+pub.Host) {
				writeErr(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
			if r.ContentLength > 0 && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				writeErr(w, http.StatusUnsupportedMediaType, "expected application/json")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		next.ServeHTTP(w, r)
	})
}

type ctxKey struct{}

func userID(r *http.Request) string { return r.Context().Value(ctxKey{}).(string) }

func (a *API) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "not signed in")
			return
		}
		uid, err := a.signer.VerifySession(c.Value)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "session expired")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, uid)))
	}
}

// ---- auth ----

var emailRe = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,255}$`)

func (a *API) devLogin(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.DevLogin {
		writeErr(w, http.StatusNotFound, "dev login disabled")
		return
	}
	var req struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		req.Name = "dev"
	}
	if req.Email == "" {
		req.Email = strings.ToLower(regexp.MustCompile(`[^a-zA-Z0-9]+`).ReplaceAllString(req.Name, ".")) + "@dev.local"
	}
	if !emailRe.MatchString(req.Email) || len(req.Name) > 80 {
		writeErr(w, http.StatusBadRequest, "invalid name or email")
		return
	}
	u, err := a.store.UpsertUser(r.Context(), req.Email, req.Name, "dev")
	if err != nil {
		a.internal(w, err)
		return
	}
	a.setSessionCookie(w, u.ID)
	writeJSON(w, 200, u)
}

func (a *API) setSessionCookie(w http.ResponseWriter, uid string) {
	tok, exp, err := a.signer.IssueSession(uid, sessionTTL)
	if err != nil {
		a.internal(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: tok, Path: "/", Expires: exp,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: a.secureCookies(),
	})
}

func (a *API) secureCookies() bool { return strings.HasPrefix(a.cfg.PublicURL, "https://") }

func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	u, err := a.store.GetUser(r.Context(), userID(r))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusUnauthorized, "user no longer exists")
		return
	}
	if err != nil {
		a.internal(w, err)
		return
	}
	writeJSON(w, 200, u)
}

// ---- workspaces ----

func (a *API) ownWorkspace(w http.ResponseWriter, r *http.Request) (store.Workspace, bool) {
	ws, err := a.store.GetWorkspace(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && ws.OwnerID != userID(r)) {
		writeErr(w, http.StatusNotFound, "workspace not found")
		return ws, false
	}
	if err != nil {
		a.internal(w, err)
		return ws, false
	}
	return ws, true
}

func (a *API) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.ListWorkspaces(r.Context(), userID(r))
	if err != nil {
		a.internal(w, err)
		return
	}
	if list == nil {
		list = []store.Workspace{}
	}
	writeJSON(w, 200, list)
}

func (a *API) createWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Template string `json:"template"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 80 {
		writeErr(w, http.StatusBadRequest, "name must be 1–80 characters")
		return
	}
	if req.Template == "" {
		req.Template = "blank"
	}
	if a.cfg.MaxWorkspacesPerUser > 0 {
		list, err := a.store.ListWorkspaces(r.Context(), userID(r))
		if err != nil {
			a.internal(w, err)
			return
		}
		if len(list) >= a.cfg.MaxWorkspacesPerUser {
			writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("you can have at most %d workspaces; delete one first", a.cfg.MaxWorkspacesPerUser))
			return
		}
	}
	tpl, ok := templateByID(req.Template)
	if !ok {
		writeErr(w, http.StatusBadRequest, "unknown template")
		return
	}
	ws, err := a.store.CreateWorkspace(r.Context(), store.Workspace{
		OwnerID: userID(r), Name: req.Name, Template: tpl.ID, LanguageHint: tpl.Language,
		PracticeMode: "normal", PastePolicy: a.cfg.PastePolicyDefault, DiskQuotaGB: 10,
	})
	if err != nil {
		a.internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ws)
}

func (a *API) getWorkspace(w http.ResponseWriter, r *http.Request) {
	if ws, ok := a.ownWorkspace(w, r); ok {
		writeJSON(w, 200, ws)
	}
}

func (a *API) patchWorkspace(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.ownWorkspace(w, r)
	if !ok {
		return
	}
	var req struct {
		Name         *string `json:"name"`
		PracticeMode *string `json:"practice_mode"`
		PastePolicy  *string `json:"paste_policy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" || len(n) > 80 {
			writeErr(w, http.StatusBadRequest, "name must be 1–80 characters")
			return
		}
		ws.Name = n
	}
	if req.PracticeMode != nil {
		if !store.PracticeModes[*req.PracticeMode] {
			writeErr(w, http.StatusBadRequest, "practice_mode must be normal, focus or interview")
			return
		}
		ws.PracticeMode = *req.PracticeMode
	}
	if req.PastePolicy != nil {
		if !store.PastePolicies[*req.PastePolicy] {
			writeErr(w, http.StatusBadRequest, "paste_policy must be allow, log, limit or block")
			return
		}
		ws.PastePolicy = *req.PastePolicy
	}
	ws, err := a.store.UpdateWorkspace(r.Context(), ws)
	if err != nil {
		a.internal(w, err)
		return
	}
	writeJSON(w, 200, ws)
}

func (a *API) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.ownWorkspace(w, r)
	if !ok {
		return
	}
	if err := a.orch.PurgeWorkspace(r.Context(), ws.ID); err != nil {
		a.log.Warn("purge workspace", "workspace", ws.ID, "err", err)
	}
	if err := a.store.DeleteWorkspace(r.Context(), ws.ID); err != nil {
		a.internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// createSession binds a sandbox and returns a short-lived gateway token.
func (a *API) createSession(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.ownWorkspace(w, r)
	if !ok {
		return
	}
	if !a.sessionLimit.allow(userID(r), time.Now()) {
		writeErr(w, http.StatusTooManyRequests, "too many sessions started in the last hour; try again later")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	route, err := a.orch.Acquire(ctx, orchestrator.AcquireRequest{WorkspaceID: ws.ID, Template: ws.Template, Owner: userID(r)})
	if err != nil {
		var le *orchestrator.LimitError
		if errors.As(err, &le) {
			writeErr(w, http.StatusTooManyRequests, le.Msg)
			return
		}
		a.log.Error("acquire sandbox", "workspace", ws.ID, "err", err)
		writeErr(w, http.StatusServiceUnavailable, "could not start a sandbox, please try again")
		return
	}
	sid := token.RandomID("s_")
	tok, exp, err := a.signer.IssueGateway(userID(r), ws.ID, route.SandboxID, sid)
	if err != nil {
		a.internal(w, err)
		return
	}
	if err := a.store.CreateSession(r.Context(), store.Session{ID: sid, WorkspaceID: ws.ID, SandboxID: route.SandboxID, UserID: userID(r)}); err != nil {
		a.log.Warn("record session", "err", err)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"session_id":  sid,
		"sandbox_id":  route.SandboxID,
		"runtime":     route.Runtime,
		"gateway_url": a.cfg.GatewayURL,
		"token":       tok,
		"expires_at":  exp,
		"workspace":   ws,
	})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (a *API) internal(w http.ResponseWriter, err error) {
	a.log.Error("internal error", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}
