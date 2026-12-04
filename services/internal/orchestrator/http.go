package orchestrator

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/unpilot/unpilot/services/internal/router"
)

// Acquirer is what the API needs from the orchestrator. *Orchestrator
// implements it in-process; Client implements it over HTTP.
type Acquirer interface {
	Acquire(ctx context.Context, req AcquireRequest) (router.Route, error)
	ReleaseWorkspace(ctx context.Context, workspaceID string) error
	PurgeWorkspace(ctx context.Context, workspaceID string) error
}

type acquireReq = AcquireRequest

// Handler exposes the orchestrator on the internal network. Every request
// must carry the shared internal secret.
func Handler(o *Orchestrator, secret string) http.Handler {
	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			got := r.Header.Get("X-Unpilot-Internal")
			if subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("POST /v1/acquire", auth(func(w http.ResponseWriter, r *http.Request) {
		var req acquireReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.WorkspaceID == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		rt, err := o.Acquire(r.Context(), req)
		var le *LimitError
		if errors.As(err, &le) {
			http.Error(w, le.Msg, http.StatusTooManyRequests)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(rt)
	}))
	mux.HandleFunc("POST /v1/release", auth(func(w http.ResponseWriter, r *http.Request) {
		var req acquireReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.WorkspaceID == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := o.ReleaseWorkspace(r.Context(), req.WorkspaceID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /v1/purge", auth(func(w http.ResponseWriter, r *http.Request) {
		var req acquireReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.WorkspaceID == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := o.PurgeWorkspace(r.Context(), req.WorkspaceID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	return mux
}

// Client calls a remote orchestrator.
type Client struct {
	BaseURL string
	Secret  string
	HTTP    *http.Client
}

func NewClient(base, secret string) *Client {
	return &Client{BaseURL: base, Secret: secret, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

func (c *Client) post(ctx context.Context, path string, body any, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Unpilot-Internal", c.Secret)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var msg bytes.Buffer
		_, _ = msg.ReadFrom(resp.Body)
		if resp.StatusCode == http.StatusTooManyRequests {
			return &LimitError{Msg: string(bytes.TrimSpace(msg.Bytes()))}
		}
		return fmt.Errorf("orchestrator %s: %s: %s", path, resp.Status, bytes.TrimSpace(msg.Bytes()))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *Client) Acquire(ctx context.Context, req AcquireRequest) (router.Route, error) {
	var r router.Route
	err := c.post(ctx, "/v1/acquire", req, &r)
	return r, err
}

func (c *Client) ReleaseWorkspace(ctx context.Context, ws string) error {
	return c.post(ctx, "/v1/release", acquireReq{WorkspaceID: ws}, nil)
}

func (c *Client) PurgeWorkspace(ctx context.Context, ws string) error {
	return c.post(ctx, "/v1/purge", acquireReq{WorkspaceID: ws}, nil)
}
