package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/unpilot/unpilot/services/internal/token"
)

// OAuth sign-in (ARCHITECTURE.md §3.2 "POST /auth/*"): authorization-code
// flow with PKCE against GitHub or Google. The browser only ever sees our
// session cookie; provider tokens are used once to read the verified email
// and then dropped.

const (
	oauthCookie = "unpilot_oauth"
	oauthTTL    = 10 * time.Minute
)

// OAuthProvider is one configured identity provider. The endpoint fields
// default per provider and are overridable for tests.
type OAuthProvider struct {
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	APIURL       string // GitHub: https://api.github.com; Google: userinfo endpoint
}

func (p OAuthProvider) withDefaults(name string) OAuthProvider {
	switch name {
	case "github":
		p.AuthURL = orDefault(p.AuthURL, "https://github.com/login/oauth/authorize")
		p.TokenURL = orDefault(p.TokenURL, "https://github.com/login/oauth/access_token")
		p.APIURL = orDefault(p.APIURL, "https://api.github.com")
	case "google":
		p.AuthURL = orDefault(p.AuthURL, "https://accounts.google.com/o/oauth2/v2/auth")
		p.TokenURL = orDefault(p.TokenURL, "https://oauth2.googleapis.com/token")
		p.APIURL = orDefault(p.APIURL, "https://openidconnect.googleapis.com/v1/userinfo")
	}
	return p
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

var scopes = map[string]string{
	"github": "read:user user:email",
	"google": "openid email profile",
}

// identity is what a provider tells us about the user.
type identity struct {
	Email string
	Name  string
	Login string // GitHub username, for "github:<login>" allowlist entries
}

func (a *API) provider(name string) (OAuthProvider, bool) {
	p, ok := a.cfg.OAuth[name]
	if !ok || p.ClientID == "" || p.ClientSecret == "" {
		return OAuthProvider{}, false
	}
	return p.withDefaults(name), true
}

func (a *API) callbackURL(name string) string {
	return strings.TrimRight(a.cfg.PublicURL, "/") + "/api/auth/" + name + "/callback"
}

// providers tells the login page which buttons to show.
func (a *API) providers(w http.ResponseWriter, r *http.Request) {
	list := []string{}
	for _, n := range []string{"github", "google"} {
		if _, ok := a.provider(n); ok {
			list = append(list, n)
		}
	}
	writeJSON(w, 200, map[string]any{"providers": list, "dev": a.cfg.DevLogin})
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (a *API) oauthStart(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	p, ok := a.provider(name)
	if !ok {
		writeErr(w, http.StatusNotFound, "sign-in provider not configured")
		return
	}
	state, verifier := token.RandomID(""), token.RandomID("")+token.RandomID("")
	http.SetCookie(w, &http.Cookie{
		Name: oauthCookie, Value: name + "." + state + "." + verifier, Path: "/",
		MaxAge: int(oauthTTL / time.Second), HttpOnly: true,
		// Lax: the cookie must come back on the provider's top-level redirect.
		SameSite: http.SameSiteLaxMode, Secure: a.secureCookies(),
	})
	q := url.Values{
		"client_id":             {p.ClientID},
		"redirect_uri":          {a.callbackURL(name)},
		"response_type":         {"code"},
		"scope":                 {scopes[name]},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	if name == "google" {
		q.Set("prompt", "select_account")
	}
	http.Redirect(w, r, p.AuthURL+"?"+q.Encode(), http.StatusFound)
}

func (a *API) oauthCallback(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	fail := func(msg string, err error) {
		if err != nil {
			a.log.Warn("oauth sign-in failed", "provider", name, "err", err)
		}
		http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
		http.Redirect(w, r, strings.TrimRight(a.cfg.PublicURL, "/")+"/?auth_error="+url.QueryEscape(msg), http.StatusFound)
	}
	p, ok := a.provider(name)
	if !ok {
		fail("sign-in provider not configured", nil)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		fail("sign-in was cancelled", nil)
		return
	}
	c, err := r.Cookie(oauthCookie)
	if err != nil {
		fail("sign-in expired, please try again", nil)
		return
	}
	parts := strings.SplitN(c.Value, ".", 3)
	state := r.URL.Query().Get("state")
	if len(parts) != 3 || parts[0] != name || state == "" || subtle.ConstantTimeCompare([]byte(parts[1]), []byte(state)) != 1 {
		fail("sign-in state mismatch, please try again", nil)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		fail("sign-in failed", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	access, err := a.exchange(ctx, name, p, code, parts[2])
	if err != nil {
		fail("sign-in failed", err)
		return
	}
	var id identity
	switch name {
	case "github":
		id, err = a.githubIdentity(ctx, p, access)
	case "google":
		id, err = a.googleIdentity(ctx, p, access)
	}
	if err != nil {
		fail("could not read a verified email from your account", err)
		return
	}
	if !a.allowed(name, id) {
		a.log.Info("sign-in refused: not on UNPILOT_ALLOWED_USERS", "provider", name, "email", id.Email)
		fail("this server is invite-only and your account is not on the list", nil)
		return
	}
	if id.Name == "" {
		id.Name = orDefault(id.Login, strings.SplitN(id.Email, "@", 2)[0])
	}
	if len(id.Name) > 80 {
		id.Name = id.Name[:80]
	}
	u, err := a.store.UpsertUser(r.Context(), strings.ToLower(id.Email), id.Name, name)
	if err != nil {
		fail("sign-in failed", err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	a.setSessionCookie(w, u.ID)
	http.Redirect(w, r, strings.TrimRight(a.cfg.PublicURL, "/")+"/", http.StatusFound)
}

var httpClient = &http.Client{Timeout: 15 * time.Second}

func getJSON(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %s", req.Method, req.URL.Host+req.URL.Path, resp.Status)
	}
	return json.Unmarshal(body, out)
}

func (a *API) exchange(ctx context.Context, name string, p OAuthProvider, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {a.callbackURL(name)},
		"client_id":     {p.ClientID},
		"client_secret": {p.ClientSecret},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := getJSON(req, &tok); err != nil {
		return "", err
	}
	if tok.AccessToken == "" {
		return "", fmt.Errorf("token exchange: %s", orDefault(tok.Error, "no access_token"))
	}
	return tok.AccessToken, nil
}

func bearer(ctx context.Context, u, access string) *http.Request {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+access)
	return req
}

func (a *API) githubIdentity(ctx context.Context, p OAuthProvider, access string) (identity, error) {
	var u struct {
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	if err := getJSON(bearer(ctx, p.APIURL+"/user", access), &u); err != nil {
		return identity{}, err
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := getJSON(bearer(ctx, p.APIURL+"/user/emails", access), &emails); err != nil {
		return identity{}, err
	}
	for _, e := range emails {
		if e.Primary && e.Verified && emailRe.MatchString(e.Email) {
			return identity{Email: e.Email, Name: u.Name, Login: u.Login}, nil
		}
	}
	return identity{}, errors.New("github: no verified primary email")
}

func (a *API) googleIdentity(ctx context.Context, p OAuthProvider, access string) (identity, error) {
	var u struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := getJSON(bearer(ctx, p.APIURL, access), &u); err != nil {
		return identity{}, err
	}
	if !u.EmailVerified || !emailRe.MatchString(u.Email) {
		return identity{}, errors.New("google: email not verified")
	}
	return identity{Email: u.Email, Name: u.Name}, nil
}

// allowed applies UNPILOT_ALLOWED_USERS. Entries: an email address,
// "@example.com" for a whole domain, or "github:<login>". An empty list lets
// anyone with a verified account in.
func (a *API) allowed(provider string, id identity) bool {
	if len(a.cfg.AllowedUsers) == 0 {
		return true
	}
	email := strings.ToLower(id.Email)
	for _, e := range a.cfg.AllowedUsers {
		e = strings.ToLower(strings.TrimSpace(e))
		switch {
		case e == "":
		case strings.HasPrefix(e, "github:"):
			if provider == "github" && id.Login != "" && strings.EqualFold(e[len("github:"):], id.Login) {
				return true
			}
		case strings.HasPrefix(e, "@"):
			if strings.HasSuffix(email, e) {
				return true
			}
		case e == email:
			return true
		}
	}
	return false
}
