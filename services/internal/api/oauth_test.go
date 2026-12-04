package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/unpilot/unpilot/services/internal/store"
	"github.com/unpilot/unpilot/services/internal/token"
)

// fakeGitHub plays the provider: it checks the PKCE verifier against the
// challenge sent at /authorize and returns a fixed identity.
func fakeGitHub(t *testing.T, login, email string) *httptest.Server {
	var challenge string
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		challenge = r.URL.Query().Get("code_challenge")
		cb := r.URL.Query().Get("redirect_uri") + "?code=c0de&state=" + url.QueryEscape(r.URL.Query().Get("state"))
		http.Redirect(w, r, cb, http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "c0de" || pkceChallenge(r.Form.Get("code_verifier")) != challenge || r.Form.Get("client_secret") != "sec" {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "bad_verification_code"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok"})
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"login": login, "name": ""})
	})
	mux.HandleFunc("/user/emails", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"email": "other@x.test", "primary": false, "verified": true},
			{"email": email, "primary": true, "verified": true},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// oauthServer serves the API under /api on the same origin as PublicURL, as
// Caddy does in production.
func oauthServer(t *testing.T, gh *httptest.Server, allowed []string) (*httptest.Server, *http.Client) {
	signer, _ := token.NewSigner("0123456789abcdef0123456789abcdef")
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a := New(Config{
		PublicURL: srv.URL, GatewayURL: "/gw/session",
		OAuth: map[string]OAuthProvider{"github": {
			ClientID: "id", ClientSecret: "sec",
			AuthURL: gh.URL + "/authorize", TokenURL: gh.URL + "/token", APIURL: gh.URL,
		}},
		AllowedUsers: allowed,
	}, store.NewMemory(token.RandomID), &fakeOrch{}, signer, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux.Handle("/api/", http.StripPrefix("/api", a.Handler()))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("app")) })
	jar, _ := cookiejar.New(nil)
	return srv, &http.Client{Jar: jar}
}

func TestGitHubSignIn(t *testing.T) {
	gh := fakeGitHub(t, "octo", "Octo@Example.com")
	srv, c := oauthServer(t, gh, nil)

	_, m := do(t, c, "GET", srv.URL+"/api/auth/providers", "")
	if ps, _ := m["providers"].([]any); len(ps) != 1 || ps[0] != "github" || m["dev"] != false {
		t.Fatalf("providers = %v", m)
	}
	resp, _ := do(t, c, "GET", srv.URL+"/api/auth/github/start", "")
	if resp.Request.URL.Path != "/" || resp.Request.URL.RawQuery != "" {
		t.Fatalf("ended at %s", resp.Request.URL)
	}
	resp, m = do(t, c, "GET", srv.URL+"/api/me", "")
	if resp.StatusCode != 200 || m["email"] != "octo@example.com" || m["display_name"] != "octo" {
		t.Fatalf("me = %d %v", resp.StatusCode, m)
	}
	// Dev login stays off.
	if resp, _ := do(t, c, "POST", srv.URL+"/api/auth/dev", `{"name":"x"}`); resp.StatusCode != 404 {
		t.Fatalf("dev login status %d", resp.StatusCode)
	}
}

func TestSignInAllowlist(t *testing.T) {
	gh := fakeGitHub(t, "octo", "octo@example.com")
	for _, tc := range []struct {
		allowed []string
		ok      bool
	}{
		{[]string{"github:Octo"}, true},
		{[]string{"@example.com"}, true},
		{[]string{"octo@example.com"}, true},
		{[]string{"someone@else.com", "github:other", "@example.org"}, false},
	} {
		srv, c := oauthServer(t, gh, tc.allowed)
		resp, _ := do(t, c, "GET", srv.URL+"/api/auth/github/start", "")
		refused := strings.Contains(resp.Request.URL.RawQuery, "auth_error")
		me, _ := do(t, c, "GET", srv.URL+"/api/me", "")
		if refused == tc.ok || (me.StatusCode == 200) != tc.ok {
			t.Errorf("allowed=%v: refused=%v me=%d", tc.allowed, refused, me.StatusCode)
		}
	}
}

func TestCallbackRejectsForgedState(t *testing.T) {
	gh := fakeGitHub(t, "octo", "octo@example.com")
	srv, c := oauthServer(t, gh, nil)
	// No start: no state cookie, as in a login-CSRF attempt.
	resp, _ := do(t, c, "GET", srv.URL+"/api/auth/github/callback?code=c0de&state=abc", "")
	if !strings.Contains(resp.Request.URL.RawQuery, "auth_error") {
		t.Fatalf("forged callback accepted: %s", resp.Request.URL)
	}
	if me, _ := do(t, c, "GET", srv.URL+"/api/me", ""); me.StatusCode != 401 {
		t.Fatalf("signed in after forged callback")
	}
}

func TestUnconfiguredProvider(t *testing.T) {
	gh := fakeGitHub(t, "octo", "octo@example.com")
	srv, c := oauthServer(t, gh, nil)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if resp, _ := do(t, c, "GET", srv.URL+"/api/auth/google/start", ""); resp.StatusCode != 404 {
		t.Fatalf("google start = %d", resp.StatusCode)
	}
}
