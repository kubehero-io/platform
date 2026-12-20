// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

//go:build integration

package proposals

import (
	"context"
	"testing"
	"time"

	"github.com/kubehero-io/platform/services/control-plane/internal/pgtest"
	"github.com/kubehero-io/platform/services/control-plane/internal/store"
)

func TestPGStore(t *testing.T) {
	storeSuite(t, &PGStore{DB: pgtest.Open(t, "proposals_store")})
}

// TestPolicyMirror covers the operator sync channel end to end against
// Postgres: the operator reports what it sees, an admin's arm request
// is handed back, and it clears once the operator has applied it. No
// cluster needs to be registered.
func TestPolicyMirror(t *testing.T) {
	db := pgtest.Open(t, "policy_mirror")
	pg := &store.PoliciesPG{DB: db}
	ctx := context.Background()
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	obs := func(armedCap bool) []store.ObservedPolicy {
		return []store.ObservedPolicy{
			{Kind: "BudgetPolicy", Namespace: "", Name: "team-shop", SpecJSON: []byte(`{"ceiling":"1000"}`), Generation: 1},
			{Kind: "CeilingPolicy", Namespace: "", Name: "shop-cap", SpecJSON: []byte(`{"budgetRef":"team-shop"}`), Generation: 3, Armed: armedCap},
		}
	}

	// Arming a policy nobody has reported yet is NotFound, not a silent no-op.
	if _, err := pg.SetArmedByName(ctx, "kubehero", "shop-cap", true, "alice"); err == nil {
		t.Fatal("want NotFound before the first sync")
	}

	intents, err := pg.SyncObserved(ctx, "kubehero", obs(false), t0)
	if err != nil || len(intents) != 0 {
		t.Fatalf("first sync: intents=%v err=%v", intents, err)
	}
	rows, err := pg.ListAll(ctx, "")
	if err != nil || len(rows) != 2 {
		t.Fatalf("mirror: %d rows, err=%v", len(rows), err)
	}
	if rows[0].ClusterSlug != "kubehero" || rows[1].Name != "shop-cap" || rows[1].Armed {
		t.Fatalf("rows: %+v %+v", rows[0], rows[1])
	}
	if byCluster, _ := pg.ListAll(ctx, "kubehero"); len(byCluster) != 2 {
		t.Fatalf("filter by cluster reference: %d", len(byCluster))
	}
	if other, _ := pg.ListAll(ctx, "elsewhere"); len(other) != 0 {
		t.Fatalf("filter by another cluster: %d", len(other))
	}

	// An admin arms it: recorded as a request, shown as armed at once.
	p, err := pg.SetArmedByName(ctx, "kubehero", "shop-cap", true, "alice")
	if err != nil || !p.Armed || p.Kind != "CeilingPolicy" {
		t.Fatalf("arm: %+v err=%v", p, err)
	}
	rows, _ = pg.ListAll(ctx, "kubehero")
	if !rows[1].Armed {
		t.Fatal("the requested state should show while the request is pending")
	}

	// The operator still sees it unarmed: the request is handed over.
	intents, err = pg.SyncObserved(ctx, "kubehero", obs(false), t0.Add(30*time.Second))
	if err != nil || len(intents) != 1 || intents[0].Name != "shop-cap" || !intents[0].Armed || intents[0].By != "alice" || intents[0].Kind != "CeilingPolicy" {
		t.Fatalf("pending intent: %+v err=%v", intents, err)
	}
	// It applied the annotation and reports armed: the request clears.
	intents, err = pg.SyncObserved(ctx, "kubehero", obs(true), t0.Add(60*time.Second))
	if err != nil || len(intents) != 0 {
		t.Fatalf("after apply: %+v err=%v", intents, err)
	}
	rows, _ = pg.ListAll(ctx, "kubehero")
	if !rows[1].Armed || rows[1].ArmedAt == nil {
		t.Fatalf("observed armed: %+v", rows[1])
	}

	// Disarm round trip.
	if p, err := pg.SetArmedByName(ctx, "kubehero", "shop-cap", false, "alice"); err != nil || p.Armed {
		t.Fatalf("disarm: %+v err=%v", p, err)
	}
	intents, _ = pg.SyncObserved(ctx, "kubehero", obs(true), t0.Add(90*time.Second))
	if len(intents) != 1 || intents[0].Armed {
		t.Fatalf("disarm intent: %+v", intents)
	}
	if intents, _ = pg.SyncObserved(ctx, "kubehero", obs(false), t0.Add(120*time.Second)); len(intents) != 0 {
		t.Fatalf("disarm cleared: %+v", intents)
	}

	// A second cluster's sync does not disturb the first.
	if _, err := pg.SyncObserved(ctx, "other", obs(false)[:1], t0.Add(121*time.Second)); err != nil {
		t.Fatal(err)
	}
	if all, _ := pg.ListAll(ctx, ""); len(all) != 3 {
		t.Fatalf("two clusters: %d rows", len(all))
	}

	// A policy deleted in the cluster disappears from the mirror; the
	// spec of the one that stays is refreshed.
	left := []store.ObservedPolicy{{Kind: "BudgetPolicy", Name: "team-shop", SpecJSON: []byte(`{"ceiling":"2500"}`), Generation: 2}}
	if _, err := pg.SyncObserved(ctx, "kubehero", left, t0.Add(150*time.Second)); err != nil {
		t.Fatal(err)
	}
	rows, _ = pg.ListAll(ctx, "kubehero")
	if len(rows) != 1 || string(rows[0].SpecJSON) != `{"ceiling": "2500"}` && string(rows[0].SpecJSON) != `{"ceiling":"2500"}` || rows[0].Generation != 2 {
		t.Fatalf("after delete: %+v", rows)
	}

	// A registered cluster can be addressed by slug or UUID.
	var id string
	if err := db.QueryRowContext(ctx, `
	  INSERT INTO clusters (org_id, slug, name, cloud, region)
	  VALUES ((SELECT id FROM orgs WHERE slug = 'default'), 'kubehero', 'kubehero', 'aws', 'us-east-1')
	  RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if byID, err := pg.ListAll(ctx, id); err != nil || len(byID) != 1 || byID[0].ClusterID != id {
		t.Fatalf("list by cluster UUID: %+v err=%v", byID, err)
	}
	if _, err := pg.SetArmedByName(ctx, id, "team-shop", true, "alice"); err != nil {
		t.Fatalf("arm by cluster UUID: %v", err)
	}
}
