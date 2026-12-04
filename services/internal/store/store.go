// Package store holds control-plane data (ARCHITECTURE.md §10.1). File
// contents are never stored here; they live in the sandbox's workspace disk.
package store

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound = errors.New("store: not found")
	ErrConflict = errors.New("store: conflict")
)

type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	DisplayName  string    `json:"display_name"`
	AuthProvider string    `json:"auth_provider"`
	CreatedAt    time.Time `json:"created_at"`
}

type Workspace struct {
	ID           string    `json:"id"`
	OwnerID      string    `json:"owner_id"`
	Name         string    `json:"name"`
	Template     string    `json:"template"`
	LanguageHint string    `json:"language_hint"`
	PracticeMode string    `json:"practice_mode"` // normal | focus | interview
	PastePolicy  string    `json:"paste_policy"`  // allow | log | limit | block
	DiskQuotaGB  int       `json:"disk_quota_gb"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Session struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	SandboxID   string    `json:"sandbox_id"`
	UserID      string    `json:"user_id"`
	StartedAt   time.Time `json:"started_at"`
}

type Store interface {
	UpsertUser(ctx context.Context, email, displayName, provider string) (User, error)
	GetUser(ctx context.Context, id string) (User, error)

	CreateWorkspace(ctx context.Context, w Workspace) (Workspace, error)
	ListWorkspaces(ctx context.Context, ownerID string) ([]Workspace, error)
	GetWorkspace(ctx context.Context, id string) (Workspace, error)
	UpdateWorkspace(ctx context.Context, w Workspace) (Workspace, error)
	DeleteWorkspace(ctx context.Context, id string) error

	CreateSession(ctx context.Context, s Session) error
	Close()
}

var (
	PracticeModes = map[string]bool{"normal": true, "focus": true, "interview": true}
	PastePolicies = map[string]bool{"allow": true, "log": true, "limit": true, "block": true}
)

// ---- memory ----

type Memory struct {
	mu         sync.Mutex
	users      map[string]User
	byEmail    map[string]string
	workspaces map[string]Workspace
	sessions   map[string]Session
	newID      func(prefix string) string
}

func NewMemory(newID func(string) string) *Memory {
	return &Memory{
		users: map[string]User{}, byEmail: map[string]string{},
		workspaces: map[string]Workspace{}, sessions: map[string]Session{},
		newID: newID,
	}
}

func (m *Memory) Close() {}

func (m *Memory) UpsertUser(_ context.Context, email, name, provider string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := strings.ToLower(email)
	if id, ok := m.byEmail[key]; ok {
		u := m.users[id]
		if name != "" {
			u.DisplayName = name
		}
		m.users[id] = u
		return u, nil
	}
	u := User{ID: m.newID("u_"), Email: email, DisplayName: name, AuthProvider: provider, CreatedAt: time.Now().UTC()}
	m.users[u.ID] = u
	m.byEmail[key] = u.ID
	return u, nil
}

func (m *Memory) GetUser(_ context.Context, id string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (m *Memory) CreateWorkspace(_ context.Context, w Workspace) (Workspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w.ID == "" {
		w.ID = m.newID("w_")
	}
	if _, ok := m.workspaces[w.ID]; ok {
		return Workspace{}, ErrConflict
	}
	now := time.Now().UTC()
	w.CreatedAt, w.UpdatedAt = now, now
	m.workspaces[w.ID] = w
	return w, nil
}

func (m *Memory) ListWorkspaces(_ context.Context, owner string) ([]Workspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Workspace
	for _, w := range m.workspaces {
		if w.OwnerID == owner {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (m *Memory) GetWorkspace(_ context.Context, id string) (Workspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workspaces[id]
	if !ok {
		return Workspace{}, ErrNotFound
	}
	return w, nil
}

func (m *Memory) UpdateWorkspace(_ context.Context, w Workspace) (Workspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.workspaces[w.ID]
	if !ok {
		return Workspace{}, ErrNotFound
	}
	w.CreatedAt = old.CreatedAt
	w.UpdatedAt = time.Now().UTC()
	m.workspaces[w.ID] = w
	return w, nil
}

func (m *Memory) DeleteWorkspace(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.workspaces[id]; !ok {
		return ErrNotFound
	}
	delete(m.workspaces, id)
	return nil
}

func (m *Memory) CreateSession(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.ID] = s
	return nil
}
