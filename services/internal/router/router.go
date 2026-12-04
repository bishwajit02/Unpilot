// Package router stores sandbox routing (ARCHITECTURE.md §10.2):
// sandbox:<id> → {node, addr, workspace}, plus single-use token markers and
// activity timestamps for idle detection.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrNotFound = errors.New("router: not found")

type Route struct {
	SandboxID   string    `json:"sandbox_id"`
	WorkspaceID string    `json:"workspace_id"`
	Owner       string    `json:"owner,omitempty"` // user id, for per-user limits
	Node        string    `json:"node"`
	Addr        string    `json:"addr"` // docker-exec://<ctr>, unix:///path, tcp://host:port
	AgentToken  string    `json:"agent_token"`
	Runtime     string    `json:"runtime"`
	LastActive  time.Time `json:"last_active"`
	Sessions    int       `json:"sessions"`
}

type Router interface {
	Put(ctx context.Context, r Route) error
	Get(ctx context.Context, sandboxID string) (Route, error)
	ByWorkspace(ctx context.Context, workspaceID string) (Route, error)
	Delete(ctx context.Context, sandboxID string) error
	// SessionDelta adjusts the open-session count and bumps LastActive.
	SessionDelta(ctx context.Context, sandboxID string, delta int) error
	Touch(ctx context.Context, sandboxID string) error
	List(ctx context.Context) ([]Route, error)
	// UseOnce returns true the first time key is seen within ttl.
	UseOnce(ctx context.Context, key string, ttl time.Duration) (bool, error)
}

// ---- memory ----

type Memory struct {
	mu     sync.Mutex
	routes map[string]Route
	used   map[string]time.Time
}

func NewMemory() *Memory {
	return &Memory{routes: map[string]Route{}, used: map[string]time.Time{}}
}

func (m *Memory) Put(_ context.Context, r Route) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.LastActive.IsZero() {
		r.LastActive = time.Now()
	}
	m.routes[r.SandboxID] = r
	return nil
}

func (m *Memory) Get(_ context.Context, id string) (Route, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.routes[id]
	if !ok {
		return Route{}, ErrNotFound
	}
	return r, nil
}

func (m *Memory) ByWorkspace(_ context.Context, ws string) (Route, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.routes {
		if r.WorkspaceID == ws {
			return r, nil
		}
	}
	return Route{}, ErrNotFound
}

func (m *Memory) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.routes, id)
	return nil
}

func (m *Memory) SessionDelta(_ context.Context, id string, delta int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.routes[id]
	if !ok {
		return ErrNotFound
	}
	r.Sessions = max(0, r.Sessions+delta)
	r.LastActive = time.Now()
	m.routes[id] = r
	return nil
}

func (m *Memory) Touch(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.routes[id]
	if !ok {
		return ErrNotFound
	}
	r.LastActive = time.Now()
	m.routes[id] = r
	return nil
}

func (m *Memory) List(_ context.Context) ([]Route, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Route, 0, len(m.routes))
	for _, r := range m.routes {
		out = append(out, r)
	}
	return out, nil
}

func (m *Memory) UseOnce(_ context.Context, key string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for k, exp := range m.used {
		if now.After(exp) {
			delete(m.used, k)
		}
	}
	if _, seen := m.used[key]; seen {
		return false, nil
	}
	m.used[key] = now.Add(ttl)
	return true, nil
}

// ---- redis ----

type Redis struct{ c *redis.Client }

func NewRedis(url string) (*Redis, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	return &Redis{c: redis.NewClient(opts)}, nil
}

func (r *Redis) Ping(ctx context.Context) error { return r.c.Ping(ctx).Err() }

const (
	keySandbox   = "sandbox:"
	keyWorkspace = "ws-sandbox:"
	keySandboxes = "sandboxes"
	keyUsed      = "used:"
)

func (r *Redis) Put(ctx context.Context, rt Route) error {
	if rt.LastActive.IsZero() {
		rt.LastActive = time.Now()
	}
	b, _ := json.Marshal(rt)
	_, err := r.c.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, keySandbox+rt.SandboxID, b, 0)
		p.Set(ctx, keyWorkspace+rt.WorkspaceID, rt.SandboxID, 0)
		p.SAdd(ctx, keySandboxes, rt.SandboxID)
		return nil
	})
	return err
}

func (r *Redis) Get(ctx context.Context, id string) (Route, error) {
	b, err := r.c.Get(ctx, keySandbox+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return Route{}, ErrNotFound
	}
	if err != nil {
		return Route{}, err
	}
	var rt Route
	return rt, json.Unmarshal(b, &rt)
}

func (r *Redis) ByWorkspace(ctx context.Context, ws string) (Route, error) {
	id, err := r.c.Get(ctx, keyWorkspace+ws).Result()
	if errors.Is(err, redis.Nil) {
		return Route{}, ErrNotFound
	}
	if err != nil {
		return Route{}, err
	}
	return r.Get(ctx, id)
}

func (r *Redis) Delete(ctx context.Context, id string) error {
	rt, err := r.Get(ctx, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	_, err = r.c.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, keySandbox+id)
		if rt.WorkspaceID != "" {
			p.Del(ctx, keyWorkspace+rt.WorkspaceID)
		}
		p.SRem(ctx, keySandboxes, id)
		return nil
	})
	return err
}

// update applies fn to the stored route with optimistic locking.
func (r *Redis) update(ctx context.Context, id string, fn func(*Route)) error {
	key := keySandbox + id
	return r.c.Watch(ctx, func(tx *redis.Tx) error {
		b, err := tx.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var rt Route
		if err := json.Unmarshal(b, &rt); err != nil {
			return err
		}
		fn(&rt)
		nb, _ := json.Marshal(rt)
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.Set(ctx, key, nb, 0)
			return nil
		})
		return err
	}, key)
}

func (r *Redis) SessionDelta(ctx context.Context, id string, delta int) error {
	return r.update(ctx, id, func(rt *Route) {
		rt.Sessions = max(0, rt.Sessions+delta)
		rt.LastActive = time.Now()
	})
}

func (r *Redis) Touch(ctx context.Context, id string) error {
	return r.update(ctx, id, func(rt *Route) { rt.LastActive = time.Now() })
}

func (r *Redis) List(ctx context.Context) ([]Route, error) {
	ids, err := r.c.SMembers(ctx, keySandboxes).Result()
	if err != nil {
		return nil, err
	}
	out := make([]Route, 0, len(ids))
	for _, id := range ids {
		rt, err := r.Get(ctx, id)
		if err == nil {
			out = append(out, rt)
		}
	}
	return out, nil
}

func (r *Redis) UseOnce(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return r.c.SetNX(ctx, keyUsed+key, 1, ttl).Result()
}
