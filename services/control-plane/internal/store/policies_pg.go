// SPDX-License-Identifier: BUSL-1.1
package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type PoliciesPG struct{ DB *sql.DB }

func (s *PoliciesPG) Upsert(ctx context.Context, p *Policy) error {
	const q = `
	  INSERT INTO policies (cluster_id, kind, namespace, name, spec, generation)
	  VALUES ($1, $2, $3, $4, $5, $6)
	  ON CONFLICT (cluster_id, kind, namespace, name) DO UPDATE SET
	    spec       = EXCLUDED.spec,
	    generation = EXCLUDED.generation
	  RETURNING id, updated_at`
	return s.DB.QueryRowContext(ctx, q,
		p.ClusterID, p.Kind, p.Namespace, p.Name, p.SpecJSON, p.Generation,
	).Scan(&p.ID, &p.UpdatedAt)
}

func (s *PoliciesPG) Get(ctx context.Context, id string) (*Policy, error) {
	const q = `
	  SELECT id::text, COALESCE(cluster_id::text, cluster_ref), kind, namespace, name, spec,
	         armed, armed_by::text, armed_at, generation, last_eval,
	         COALESCE(last_eval_result,''), updated_at
	  FROM policies WHERE id = $1`
	p := &Policy{}
	var armedBy sql.NullString
	err := s.DB.QueryRowContext(ctx, q, id).Scan(
		&p.ID, &p.ClusterID, &p.Kind, &p.Namespace, &p.Name, &p.SpecJSON,
		&p.Armed, &armedBy, &p.ArmedAt, &p.Generation, &p.LastEval,
		&p.LastEvalResult, &p.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("policy %s not found", id)
	}
	if armedBy.Valid {
		p.ArmedByUserID = &armedBy.String
	}
	return p, err
}

func (s *PoliciesPG) List(ctx context.Context, clusterID string) ([]*Policy, error) {
	const q = `
	  SELECT id::text, COALESCE(cluster_id::text, cluster_ref), kind, namespace, name, spec,
	         armed, armed_by::text, armed_at, generation, last_eval,
	         COALESCE(last_eval_result,''), updated_at
	  FROM policies WHERE cluster_id = $1 ORDER BY updated_at DESC`
	rows, err := s.DB.QueryContext(ctx, q, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Policy
	for rows.Next() {
		p := &Policy{}
		var armedBy sql.NullString
		if err := rows.Scan(&p.ID, &p.ClusterID, &p.Kind, &p.Namespace, &p.Name,
			&p.SpecJSON, &p.Armed, &armedBy, &p.ArmedAt, &p.Generation, &p.LastEval,
			&p.LastEvalResult, &p.UpdatedAt); err != nil {
			return nil, err
		}
		if armedBy.Valid {
			p.ArmedByUserID = &armedBy.String
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *PoliciesPG) Arm(ctx context.Context, id, userID string) error {
	const q = `UPDATE policies SET armed = TRUE, armed_by = $2, armed_at = $3 WHERE id = $1`
	_, err := s.DB.ExecContext(ctx, q, id, userID, time.Now().UTC())
	return err
}

func (s *PoliciesPG) Disarm(ctx context.Context, id string) error {
	const q = `UPDATE policies SET armed = FALSE, armed_by = NULL, armed_at = NULL WHERE id = $1`
	_, err := s.DB.ExecContext(ctx, q, id)
	return err
}

// clusterMatch matches a policy row against a cluster addressed by
// UUID, slug, or the reference its operator reports ($1).
const clusterMatch = `(p.cluster_ref = $1 OR p.cluster_id::text = $1
	OR p.cluster_ref IN (SELECT slug FROM clusters WHERE id::text = $1)
	OR p.cluster_ref IN (SELECT id::text FROM clusters WHERE slug = $1)
	OR p.cluster_id IN (SELECT id FROM clusters WHERE slug = $1))`

// SetArmedByName records an arm/disarm REQUEST for the policy addressed
// by (cluster, name). The control plane cannot touch the cluster: the
// operator picks the request up on its next sync, sets or removes the
// arming annotation, and reports the observed state back, which clears
// the request. Until then the returned row (and ListAll) show the
// requested state. The actor is recorded with the request and in the
// audit log.
func (s *PoliciesPG) SetArmedByName(ctx context.Context, clusterID, name string, armed bool, actor string) (*Policy, error) {
	const q = `
	  UPDATE policies p SET armed_intent = $3, armed_intent_by = $4, armed_intent_at = $5
	  WHERE p.name = $2 AND ` + clusterMatch + `
	  RETURNING p.id::text, COALESCE(p.cluster_id::text, p.cluster_ref), p.kind, p.namespace, p.name, p.spec,
	            COALESCE(p.armed_intent, p.armed), p.armed_at, p.generation, p.last_eval,
	            COALESCE(p.last_eval_result,''), p.updated_at`
	now := time.Now().UTC()
	p := &Policy{}
	var armedAt, lastEval sql.NullTime
	err := s.DB.QueryRowContext(ctx, q, clusterID, name, armed, actor, now).Scan(
		&p.ID, &p.ClusterID, &p.Kind, &p.Namespace, &p.Name, &p.SpecJSON,
		&p.Armed, &armedAt, &p.Generation, &lastEval, &p.LastEvalResult, &p.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("policy %q in cluster %s (policies appear here once that cluster's operator has reported them): %w",
			name, clusterID, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if armed {
		p.ArmedAt = &now
	}
	if lastEval.Valid {
		p.LastEval = &lastEval.Time
	}
	return p, nil
}

// ObservedPolicy is one policy as a cluster's operator sees it.
type ObservedPolicy struct {
	Kind       string
	Namespace  string
	Name       string
	SpecJSON   []byte
	Generation int64
	Armed      bool
}

// ArmIntent is a pending arm/disarm request for the operator to apply.
type ArmIntent struct {
	Kind      string
	Namespace string
	Name      string
	Armed     bool
	By        string
	Reason    string
}

// PolicySyncer is the operator-facing half of the policy mirror.
type PolicySyncer interface {
	SyncObserved(ctx context.Context, clusterRef string, observed []ObservedPolicy, now time.Time) ([]ArmIntent, error)
}

var _ PolicySyncer = (*PoliciesPG)(nil)

// maxObserved bounds one sync.
const maxObserved = 2000

// SyncObserved replaces the mirror for clusterRef with what its
// operator reports and returns the arm/disarm requests still pending.
// A request is cleared once the observed state matches it.
func (s *PoliciesPG) SyncObserved(ctx context.Context, clusterRef string, observed []ObservedPolicy, now time.Time) ([]ArmIntent, error) {
	if clusterRef == "" {
		return nil, fmt.Errorf("cluster reference is required")
	}
	if len(observed) > maxObserved {
		observed = observed[:maxObserved]
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	const up = `
	  INSERT INTO policies (cluster_ref, kind, namespace, name, spec, generation, armed, armed_at, observed_at)
	  VALUES ($1, $2, $3, $4, $5, $6, $7, CASE WHEN $7 THEN $8::timestamptz END, $8)
	  ON CONFLICT (cluster_ref, kind, namespace, name) WHERE cluster_ref <> '' DO UPDATE SET
	    spec         = EXCLUDED.spec,
	    generation   = EXCLUDED.generation,
	    armed_at     = CASE WHEN EXCLUDED.armed AND NOT policies.armed THEN EXCLUDED.observed_at
	                        WHEN NOT EXCLUDED.armed THEN NULL ELSE policies.armed_at END,
	    armed        = EXCLUDED.armed,
	    observed_at  = EXCLUDED.observed_at,
	    armed_intent = CASE WHEN policies.armed_intent = EXCLUDED.armed THEN NULL ELSE policies.armed_intent END`
	for _, o := range observed {
		spec := o.SpecJSON
		if len(spec) == 0 {
			spec = []byte("{}")
		}
		if _, err := tx.ExecContext(ctx, up, clusterRef, o.Kind, o.Namespace, o.Name, spec, o.Generation, o.Armed, now); err != nil {
			return nil, fmt.Errorf("mirror policy %s/%s: %w", o.Kind, o.Name, err)
		}
	}
	// Policies the operator no longer reports are gone from the cluster.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM policies WHERE cluster_ref = $1 AND (observed_at IS NULL OR observed_at < $2)`, clusterRef, now); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
	  SELECT kind, namespace, name, armed_intent, armed_intent_by, armed_intent_reason
	  FROM policies WHERE cluster_ref = $1 AND armed_intent IS NOT NULL`, clusterRef)
	if err != nil {
		return nil, err
	}
	var out []ArmIntent
	for rows.Next() {
		var a ArmIntent
		if err := rows.Scan(&a.Kind, &a.Namespace, &a.Name, &a.Armed, &a.By, &a.Reason); err != nil {
			rows.Close() //nolint:errcheck
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (s *PoliciesPG) RecordEval(ctx context.Context, id, result string) error {
	const q = `UPDATE policies SET last_eval = $2, last_eval_result = $3 WHERE id = $1`
	_, err := s.DB.ExecContext(ctx, q, id, time.Now().UTC(), result)
	return err
}
