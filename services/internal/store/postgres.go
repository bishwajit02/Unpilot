package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Postgres struct {
	db    *pgxpool.Pool
	newID func(string) string
}

func NewPostgres(ctx context.Context, dsn string, newID func(string) string) (*Postgres, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	p := &Postgres{db: db, newID: newID}
	if err := p.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return p, nil
}

func (p *Postgres) Close() { p.db.Close() }

// migrate applies migrations/NNN_*.sql in order, once each.
func (p *Postgres) migrate(ctx context.Context) error {
	if _, err := p.db.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	ents, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		var exists bool
		if err := p.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name=$1)`, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		sql, _ := migrations.ReadFile("migrations/" + name)
		tx, err := p.db.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(name) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrConflict
	}
	return err
}

func (p *Postgres) UpsertUser(ctx context.Context, email, name, provider string) (User, error) {
	var u User
	err := p.db.QueryRow(ctx, `
		INSERT INTO users (id, email, display_name, auth_provider) VALUES ($1, $2, $3, $4)
		ON CONFLICT (email) DO UPDATE SET display_name = COALESCE(NULLIF(EXCLUDED.display_name, ''), users.display_name)
		RETURNING id, email, display_name, auth_provider, created_at`,
		p.newID("u_"), strings.ToLower(email), name, provider,
	).Scan(&u.ID, &u.Email, &u.DisplayName, &u.AuthProvider, &u.CreatedAt)
	return u, notFound(err)
}

func (p *Postgres) GetUser(ctx context.Context, id string) (User, error) {
	var u User
	err := p.db.QueryRow(ctx, `SELECT id, email, display_name, auth_provider, created_at FROM users WHERE id=$1`, id).
		Scan(&u.ID, &u.Email, &u.DisplayName, &u.AuthProvider, &u.CreatedAt)
	return u, notFound(err)
}

const wsCols = `id, owner_id, name, template, language_hint, practice_mode, paste_policy, disk_quota_gb, created_at, updated_at`

func scanWS(row pgx.Row) (Workspace, error) {
	var w Workspace
	err := row.Scan(&w.ID, &w.OwnerID, &w.Name, &w.Template, &w.LanguageHint, &w.PracticeMode, &w.PastePolicy, &w.DiskQuotaGB, &w.CreatedAt, &w.UpdatedAt)
	return w, notFound(err)
}

func (p *Postgres) CreateWorkspace(ctx context.Context, w Workspace) (Workspace, error) {
	if w.ID == "" {
		w.ID = p.newID("w_")
	}
	return scanWS(p.db.QueryRow(ctx, `
		INSERT INTO workspaces (id, owner_id, name, template, language_hint, practice_mode, paste_policy, disk_quota_gb)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+wsCols,
		w.ID, w.OwnerID, w.Name, w.Template, w.LanguageHint, w.PracticeMode, w.PastePolicy, w.DiskQuotaGB))
}

func (p *Postgres) ListWorkspaces(ctx context.Context, owner string) ([]Workspace, error) {
	rows, err := p.db.Query(ctx, `SELECT `+wsCols+` FROM workspaces WHERE owner_id=$1 ORDER BY updated_at DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		w, err := scanWS(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (p *Postgres) GetWorkspace(ctx context.Context, id string) (Workspace, error) {
	return scanWS(p.db.QueryRow(ctx, `SELECT `+wsCols+` FROM workspaces WHERE id=$1`, id))
}

func (p *Postgres) UpdateWorkspace(ctx context.Context, w Workspace) (Workspace, error) {
	return scanWS(p.db.QueryRow(ctx, `
		UPDATE workspaces SET name=$2, practice_mode=$3, paste_policy=$4, language_hint=$5, updated_at=now()
		WHERE id=$1 RETURNING `+wsCols,
		w.ID, w.Name, w.PracticeMode, w.PastePolicy, w.LanguageHint))
}

func (p *Postgres) DeleteWorkspace(ctx context.Context, id string) error {
	tag, err := p.db.Exec(ctx, `DELETE FROM workspaces WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) CreateSession(ctx context.Context, s Session) error {
	_, err := p.db.Exec(ctx, `INSERT INTO sessions (id, workspace_id, sandbox_id, user_id) VALUES ($1,$2,$3,$4)`,
		s.ID, s.WorkspaceID, s.SandboxID, s.UserID)
	return notFound(err)
}
