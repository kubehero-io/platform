// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package proposals

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Filter narrows List.
type Filter struct {
	Clusters  []string // any of these cluster references; empty = all
	States    []string
	Kind      string
	CreatedBy string
	Limit     int
}

// Store persists proposals. Update is the only way a proposal changes
// state: it is a compare-and-set on the current state, so two
// approvers, or an approval racing an expiry, cannot both win.
type Store interface {
	// Create stores p. When an open proposal for the same (cluster,
	// kind, target) exists it is returned with existing=true and p is
	// not stored.
	Create(ctx context.Context, p *Proposal) (out *Proposal, existing bool, err error)
	Get(ctx context.Context, id string) (*Proposal, error)
	List(ctx context.Context, f Filter) ([]*Proposal, error)
	Update(ctx context.Context, id string, from []string, mut func(*Proposal)) (*Proposal, error)
	CountSince(ctx context.Context, createdBy string, since time.Time) (int, error)
	// Sweep expires undecided proposals past their expiry and fails
	// cluster changes the operator never picked up.
	Sweep(ctx context.Context, now time.Time) error
	Persistent() bool
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ─── memory ───────────────────────────────────────────────────────────

// MemoryStore backs tests and a control plane without Postgres.
type MemoryStore struct {
	mu   sync.Mutex
	rows []*Proposal
	seq  int
}

func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

func (m *MemoryStore) Persistent() bool { return false }

func clone(p *Proposal) *Proposal {
	c := *p
	c.Params = append(json.RawMessage(nil), p.Params...)
	c.Evidence = append([]Evidence(nil), p.Evidence...)
	c.Changes = append([]Change(nil), p.Changes...)
	c.ChangeIDs = append([]string(nil), p.ChangeIDs...)
	return &c
}

func (m *MemoryStore) Create(_ context.Context, p *Proposal) (*Proposal, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.Open() && r.Cluster == p.Cluster && r.Kind == p.Kind && r.Target == p.Target {
			return clone(r), true, nil
		}
	}
	m.seq++
	c := clone(p)
	c.ID = fmt.Sprintf("00000000-0000-4000-8000-%012d", m.seq)
	c.UpdatedAt = c.CreatedAt
	m.rows = append(m.rows, c)
	return clone(c), false, nil
}

func (m *MemoryStore) Get(_ context.Context, id string) (*Proposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.ID == id {
			return clone(r), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) List(_ context.Context, f Filter) ([]*Proposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Proposal
	for _, r := range m.rows {
		if len(f.Clusters) > 0 && !contains(f.Clusters, r.Cluster) {
			continue
		}
		if len(f.States) > 0 && !contains(f.States, r.State) {
			continue
		}
		if f.Kind != "" && r.Kind != f.Kind {
			continue
		}
		if f.CreatedBy != "" && r.CreatedBy != f.CreatedBy {
			continue
		}
		out = append(out, clone(r))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (m *MemoryStore) Update(_ context.Context, id string, from []string, mut func(*Proposal)) (*Proposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.ID != id {
			continue
		}
		if !contains(from, r.State) {
			return clone(r), ErrState
		}
		mut(r)
		r.UpdatedAt = time.Now().UTC()
		return clone(r), nil
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) CountSince(_ context.Context, createdBy string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.rows {
		if r.CreatedBy == createdBy && !r.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) Sweep(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		switch {
		case r.State == StateProposed && now.After(r.ExpiresAt):
			r.State, r.Result = StateExpired, "expired without a decision"
		case (r.State == StateApproved || r.State == StateApplying) && NeedsCluster(r.Kind) &&
			r.DecidedAt != nil && now.Sub(*r.DecidedAt) > ApplyTimeout:
			r.State, r.Result = StateFailed, "the cluster's operator did not apply it in time"
		}
	}
	return nil
}

// ─── Postgres ─────────────────────────────────────────────────────────

// PGStore keeps proposals in the proposals table.
type PGStore struct{ DB *sql.DB }

func (s *PGStore) Persistent() bool { return true }

const cols = `id::text, cluster, kind, target, params, rationale, evidence, changes, summary,
	expected_monthly_usd, risk, state, created_by, created_by_role, created_at, expires_at,
	decided_by, decided_via, decided_at, decision_reason, applied_at, result, change_ids, updated_at`

type scanner interface{ Scan(...any) error }

func scan(row scanner) (*Proposal, error) {
	var (
		p                                 Proposal
		params, evidence, changes, chgIDs []byte
		decided, applied                  sql.NullTime
	)
	if err := row.Scan(&p.ID, &p.Cluster, &p.Kind, &p.Target, &params, &p.Rationale, &evidence, &changes, &p.Summary,
		&p.ExpectedMonthlyUSD, &p.Risk, &p.State, &p.CreatedBy, &p.CreatedByRole, &p.CreatedAt, &p.ExpiresAt,
		&p.DecidedBy, &p.DecidedVia, &decided, &p.DecisionReason, &applied, &p.Result, &chgIDs, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.Params = params
	_ = json.Unmarshal(evidence, &p.Evidence)
	_ = json.Unmarshal(changes, &p.Changes)
	_ = json.Unmarshal(chgIDs, &p.ChangeIDs)
	if decided.Valid {
		p.DecidedAt = &decided.Time
	}
	if applied.Valid {
		p.AppliedAt = &applied.Time
	}
	return &p, nil
}

func mustJSON(v any, empty string) []byte {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return []byte(empty)
	}
	return b
}

func paramsOrEmpty(raw json.RawMessage) []byte {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []byte("{}")
	}
	return raw
}

func (s *PGStore) Create(ctx context.Context, p *Proposal) (*Proposal, bool, error) {
	const ins = `
	  INSERT INTO proposals (cluster, kind, target, params, rationale, evidence, changes, summary,
	    expected_monthly_usd, risk, state, created_by, created_by_role, created_at, expires_at)
	  VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
	  ON CONFLICT (cluster, kind, target) WHERE state IN ('proposed','approved','applying') DO NOTHING
	  RETURNING ` + cols
	out, err := scan(s.DB.QueryRowContext(ctx, ins, p.Cluster, p.Kind, p.Target, paramsOrEmpty(p.Params), p.Rationale,
		mustJSON(p.Evidence, "[]"), mustJSON(p.Changes, "[]"), p.Summary, p.ExpectedMonthlyUSD, p.Risk, p.State,
		p.CreatedBy, p.CreatedByRole, p.CreatedAt, p.ExpiresAt))
	if err == nil {
		return out, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	out, err = scan(s.DB.QueryRowContext(ctx, `SELECT `+cols+` FROM proposals
	  WHERE cluster = $1 AND kind = $2 AND target = $3 AND state IN ('proposed','approved','applying')
	  ORDER BY created_at DESC LIMIT 1`, p.Cluster, p.Kind, p.Target))
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

func (s *PGStore) Get(ctx context.Context, id string) (*Proposal, error) {
	p, err := scan(s.DB.QueryRowContext(ctx, `SELECT `+cols+` FROM proposals WHERE id::text = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *PGStore) List(ctx context.Context, f Filter) ([]*Proposal, error) {
	var (
		where []string
		args  []any
	)
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if len(f.Clusters) > 0 {
		where = append(where, "cluster = ANY("+arg(pgArray(f.Clusters))+"::text[])")
	}
	if len(f.States) > 0 {
		where = append(where, "state = ANY("+arg(pgArray(f.States))+"::text[])")
	}
	if f.Kind != "" {
		where = append(where, "kind = "+arg(f.Kind))
	}
	if f.CreatedBy != "" {
		where = append(where, "created_by = "+arg(f.CreatedBy))
	}
	q := `SELECT ` + cols + ` FROM proposals`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	q += " ORDER BY created_at DESC LIMIT " + arg(limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	var out []*Proposal
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// pgArray renders a text[] literal; database/sql has no array type.
func pgArray(vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
	}
	return "{" + strings.Join(q, ",") + "}"
}

func (s *PGStore) Update(ctx context.Context, id string, from []string, mut func(*Proposal)) (*Proposal, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	p, err := scan(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM proposals WHERE id::text = $1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !contains(from, p.State) {
		return p, ErrState
	}
	mut(p)
	out, err := scan(tx.QueryRowContext(ctx, `
	  UPDATE proposals SET state = $2, decided_by = $3, decided_via = $4, decided_at = $5, decision_reason = $6,
	    applied_at = $7, result = $8, change_ids = $9, changes = $10, summary = $11, expected_monthly_usd = $12, risk = $13
	  WHERE id::text = $1 RETURNING `+cols,
		id, p.State, p.DecidedBy, p.DecidedVia, p.DecidedAt, p.DecisionReason, p.AppliedAt, p.Result,
		mustJSON(p.ChangeIDs, "[]"), mustJSON(p.Changes, "[]"), p.Summary, p.ExpectedMonthlyUSD, p.Risk))
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (s *PGStore) CountSince(ctx context.Context, createdBy string, since time.Time) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx,
		`SELECT count(*) FROM proposals WHERE created_by = $1 AND created_at >= $2`, createdBy, since).Scan(&n)
	return n, err
}

func (s *PGStore) Sweep(ctx context.Context, now time.Time) error {
	if _, err := s.DB.ExecContext(ctx, `
	  UPDATE proposals SET state = 'expired', result = 'expired without a decision'
	  WHERE state = 'proposed' AND expires_at < $1`, now); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `
	  UPDATE proposals SET state = 'failed', result = 'the cluster''s operator did not apply it in time'
	  WHERE state IN ('approved','applying') AND kind = $2 AND decided_at < $1`,
		now.Add(-ApplyTimeout), KindRightsizingApply)
	return err
}
