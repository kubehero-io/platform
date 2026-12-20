// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package tokens

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kubehero-io/platform/services/control-plane/internal/auth"
)

// MemoryStore is for tests and for a control plane without Postgres.
type MemoryStore struct {
	mu   sync.Mutex
	rows []*Token
}

func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

func (m *MemoryStore) Create(_ context.Context, t *Token) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.Name == t.Name && r.RevokedAt == nil {
			return ErrNameTaken
		}
	}
	t.ID = uuid.NewString()
	c := *t
	m.rows = append(m.rows, &c)
	return nil
}

func (m *MemoryStore) GetByHash(_ context.Context, hash string) (*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.Hash == hash {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) List(_ context.Context) ([]*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Token, 0, len(m.rows))
	for _, r := range m.rows {
		c := *r
		out = append(out, &c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) Revoke(_ context.Context, idOrName string, at time.Time) (*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.RevokedAt == nil && ((byID(idOrName) && r.ID == idOrName) || (!byID(idOrName) && r.Name == idOrName)) {
			r.RevokedAt = &at
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) Touch(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.ID == id {
			r.LastUsedAt = &at
		}
	}
	return nil
}

// PGStore keeps tokens in the api_tokens table.
type PGStore struct{ DB *sql.DB }

const tokenCols = `id::text, name, role, token_hash, clusters, namespaces, kinds,
	created_by, created_at, expires_at, revoked_at, last_used_at`

func scanToken(row interface{ Scan(...any) error }) (*Token, error) {
	var (
		t                           Token
		role                        string
		clusters, namespaces, kinds []byte
		exp, rev, used              sql.NullTime
	)
	if err := row.Scan(&t.ID, &t.Name, &role, &t.Hash, &clusters, &namespaces, &kinds,
		&t.CreatedBy, &t.CreatedAt, &exp, &rev, &used); err != nil {
		return nil, err
	}
	t.Role = auth.Role(role)
	_ = json.Unmarshal(clusters, &t.Scopes.Clusters)
	_ = json.Unmarshal(namespaces, &t.Scopes.Namespaces)
	_ = json.Unmarshal(kinds, &t.Scopes.Kinds)
	if exp.Valid {
		t.ExpiresAt = &exp.Time
	}
	if rev.Valid {
		t.RevokedAt = &rev.Time
	}
	if used.Valid {
		t.LastUsedAt = &used.Time
	}
	return &t, nil
}

func jsonList(v []string) []byte {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return b
}

func (s *PGStore) Create(ctx context.Context, t *Token) error {
	const q = `
	  INSERT INTO api_tokens (name, role, token_hash, clusters, namespaces, kinds, created_by, created_at, expires_at)
	  VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id::text`
	err := s.DB.QueryRowContext(ctx, q, t.Name, string(t.Role), t.Hash,
		jsonList(t.Scopes.Clusters), jsonList(t.Scopes.Namespaces), jsonList(t.Scopes.Kinds),
		t.CreatedBy, t.CreatedAt, t.ExpiresAt).Scan(&t.ID)
	if err != nil && strings.Contains(err.Error(), "api_tokens_name_idx") {
		return ErrNameTaken
	}
	return err
}

func (s *PGStore) GetByHash(ctx context.Context, hash string) (*Token, error) {
	t, err := scanToken(s.DB.QueryRowContext(ctx,
		`SELECT `+tokenCols+` FROM api_tokens WHERE token_hash = $1`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

func (s *PGStore) List(ctx context.Context) ([]*Token, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT `+tokenCols+` FROM api_tokens ORDER BY created_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	var out []*Token
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PGStore) Revoke(ctx context.Context, idOrName string, at time.Time) (*Token, error) {
	// One call revokes one token: an id when the input is a UUID,
	// otherwise a name. Names cannot be UUIDs (see Build).
	match := "name = $1"
	if byID(idOrName) {
		match = "id::text = $1"
	}
	t, err := scanToken(s.DB.QueryRowContext(ctx, `
	  UPDATE api_tokens SET revoked_at = $2
	  WHERE revoked_at IS NULL AND `+match+`
	  RETURNING `+tokenCols, idOrName, at))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

func (s *PGStore) Touch(ctx context.Context, id string, at time.Time) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = $2 WHERE id::text = $1`, id, at)
	return err
}

// byID reports whether s addresses a token by id rather than by name.
func byID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil
}
