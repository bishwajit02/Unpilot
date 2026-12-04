package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unpilot/unpilot/services/internal/orchestrator"
	"github.com/unpilot/unpilot/services/internal/router"
	"github.com/unpilot/unpilot/services/internal/store"
	"github.com/unpilot/unpilot/services/internal/token"
)

type fakeOrch struct{ purged []string }

func (f *fakeOrch) Acquire(_ context.Context, req orchestrator.AcquireRequest) (router.Route, error) {
	ws := req.WorkspaceID
	return router.Route{SandboxID: "sb_" + ws, WorkspaceID: ws, Runtime: "fake", AgentToken: "never-leak-me"}, nil
}
func (f *fakeOrch) ReleaseWorkspace(context.Context, string) error { return nil }
func (f *fakeOrch) PurgeWorkspace(_ context.Context, ws string) error {
	f.purged = append(f.purged, ws)
	return nil
}

func newServer(t *testing.T) (*httptest.Server, *http.Client, *fakeOrch) {
	signer, _ := token.NewSigner("0123456789abcdef0123456789abcdef")
	orch := &fakeOrch{}
	a := New(Config{PublicURL: "http://app.test", GatewayURL: "/gw/session", DevLogin: true},
		store.NewMemory(token.RandomID), orch, signer, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return srv, &http.Client{Jar: jar}, orch
}

func do(t *testing.T, c *http.Client, method, url, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp, m
}

func TestWorkspaceLifecycle(t *testing.T) {
	srv, c, orch := newServer(t)
	if resp, _ := do(t, c, "GET", srv.URL+"/workspaces", ""); resp.StatusCode != 401 {
		t.Fatalf("unauthenticated list: %d", resp.StatusCode)
	}
	if resp, _ := do(t, c, "POST", srv.URL+"/auth/dev", `{"name":"Ada"}`); resp.StatusCode != 200 {
		t.Fatalf("login: %d", resp.StatusCode)
	}
	resp, ws := do(t, c, "POST", srv.URL+"/workspaces", `{"name":"algos","template":"cpp"}`)
	if resp.StatusCode != 201 || ws["language_hint"] != "cpp" {
		t.Fatalf("create: %d %v", resp.StatusCode, ws)
	}
	id := ws["id"].(string)

	resp, sess := do(t, c, "POST", srv.URL+"/workspaces/"+id+"/sessions", "")
	if resp.StatusCode != 201 || sess["token"] == "" || sess["gateway_url"] != "/gw/session" {
		t.Fatalf("session: %d %v", resp.StatusCode, sess)
	}
	for k := range sess {
		if strings.Contains(k, "agent") {
			t.Fatalf("session response leaks %q", k)
		}
	}

	resp, ws = do(t, c, "PATCH", srv.URL+"/workspaces/"+id, `{"practice_mode":"interview"}`)
	if resp.StatusCode != 200 || ws["practice_mode"] != "interview" {
		t.Fatalf("patch: %d %v", resp.StatusCode, ws)
	}
	if resp, _ := do(t, c, "PATCH", srv.URL+"/workspaces/"+id, `{"practice_mode":"cheat"}`); resp.StatusCode != 400 {
		t.Fatalf("invalid mode accepted: %d", resp.StatusCode)
	}
	if resp, _ := do(t, c, "DELETE", srv.URL+"/workspaces/"+id, ""); resp.StatusCode != 204 || len(orch.purged) != 1 {
		t.Fatalf("delete: %d purged=%v", resp.StatusCode, orch.purged)
	}
}

func TestOtherUsersWorkspaceIsHidden(t *testing.T) {
	srv, alice, _ := newServer(t)
	do(t, alice, "POST", srv.URL+"/auth/dev", `{"name":"alice"}`)
	_, ws := do(t, alice, "POST", srv.URL+"/workspaces", `{"name":"mine"}`)

	jar, _ := cookiejar.New(nil)
	bob := &http.Client{Jar: jar}
	do(t, bob, "POST", srv.URL+"/auth/dev", `{"name":"bob"}`)
	if resp, _ := do(t, bob, "POST", srv.URL+"/workspaces/"+ws["id"].(string)+"/sessions", ""); resp.StatusCode != 404 {
		t.Fatalf("bob opened alice's workspace: %d", resp.StatusCode)
	}
}

func TestCSRFGuard(t *testing.T) {
	srv, c, _ := newServer(t)
	do(t, c, "POST", srv.URL+"/auth/dev", `{"name":"x"}`)
	req, _ := http.NewRequest("POST", srv.URL+"/workspaces", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, _ := c.Do(req)
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin POST: %d", resp.StatusCode)
	}
	req, _ = http.NewRequest("POST", srv.URL+"/workspaces", strings.NewReader(`name=x`))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, _ = c.Do(req)
	if resp.StatusCode != 415 {
		t.Fatalf("form POST: %d", resp.StatusCode)
	}
}

func TestWorkspaceAndSessionLimits(t *testing.T) {
	signer, _ := token.NewSigner("0123456789abcdef0123456789abcdef")
	a := New(Config{PublicURL: "http://app.test", DevLogin: true, MaxWorkspacesPerUser: 1, SessionsPerHour: 2},
		store.NewMemory(token.RandomID), &fakeOrch{}, signer, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	do(t, c, "POST", srv.URL+"/auth/dev", `{"name":"lim"}`)
	_, ws := do(t, c, "POST", srv.URL+"/workspaces", `{"name":"a","template":"python"}`)
	if resp, _ := do(t, c, "POST", srv.URL+"/workspaces", `{"name":"b"}`); resp.StatusCode != 429 {
		t.Fatalf("second workspace = %d, want 429", resp.StatusCode)
	}
	url := srv.URL + "/workspaces/" + ws["id"].(string) + "/sessions"
	for i, want := range []int{201, 201, 429} {
		if resp, _ := do(t, c, "POST", url, ""); resp.StatusCode != want {
			t.Fatalf("session %d = %d, want %d", i, resp.StatusCode, want)
		}
	}
}
