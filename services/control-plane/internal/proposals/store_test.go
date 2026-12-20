// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package proposals

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// storeSuite is the contract both stores must meet; the Postgres run
// lives in integration_test.go.
func storeSuite(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	mk := func(cluster, target, by string, at time.Time) *Proposal {
		return &Proposal{
			Cluster: cluster, Kind: KindRightsizingApply, Target: target, Params: json.RawMessage(`{}`),
			Rationale: "why", Evidence: []Evidence{{Type: "note", Ref: "r"}},
			Changes: []Change{{Container: "app", CPUFromCores: 2, CPUToCores: 0.5, SavingsUSDMonth: 10, Confidence: "high", Direction: "downsize"}},
			Summary: "s", ExpectedMonthlyUSD: 10, Risk: "low", State: StateProposed,
			CreatedBy: by, CreatedByRole: "agent", CreatedAt: at, ExpiresAt: at.Add(TTL),
		}
	}

	a, existing, err := s.Create(ctx, mk("c1", "shop/Deployment/cart", "bot", t0))
	if err != nil || existing || a.ID == "" {
		t.Fatalf("create: id=%q existing=%v err=%v", a.ID, existing, err)
	}
	// Round trip.
	got, err := s.Get(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cluster != "c1" || got.Target != "shop/Deployment/cart" || len(got.Evidence) != 1 || len(got.Changes) != 1 ||
		got.Changes[0].CPUToCores != 0.5 || got.CreatedBy != "bot" || !got.ExpiresAt.Equal(t0.Add(TTL)) {
		t.Fatalf("round trip: %+v", got)
	}
	if _, err := s.Get(ctx, "00000000-0000-4000-8000-999999999999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing id: %v", err)
	}

	// One open proposal per (cluster, kind, target).
	dup, existing, err := s.Create(ctx, mk("c1", "shop/Deployment/cart", "other", t0.Add(time.Minute)))
	if err != nil || !existing || dup.ID != a.ID {
		t.Fatalf("duplicate: id=%q existing=%v err=%v", dup.ID, existing, err)
	}
	// A different cluster or target is its own proposal.
	b, existing, err := s.Create(ctx, mk("c2", "shop/Deployment/cart", "bot", t0.Add(2*time.Minute)))
	if err != nil || existing || b.ID == a.ID {
		t.Fatalf("other cluster: existing=%v err=%v", existing, err)
	}

	// Compare-and-set.
	now := t0.Add(time.Hour)
	up, err := s.Update(ctx, a.ID, []string{StateProposed}, func(p *Proposal) {
		p.State, p.DecidedBy, p.DecidedVia, p.DecidedAt, p.DecisionReason = StateApproved, "alice", "human", &now, "ok"
	})
	if err != nil || up.State != StateApproved || up.DecidedBy != "alice" || up.DecidedAt == nil || !up.DecidedAt.Equal(now) {
		t.Fatalf("approve: %+v err=%v", up, err)
	}
	if _, err := s.Update(ctx, a.ID, []string{StateProposed}, func(p *Proposal) { p.State = StateRejected }); !errors.Is(err, ErrState) {
		t.Fatalf("stale transition: %v", err)
	}
	up, err = s.Update(ctx, a.ID, []string{StateApproved, StateApplying}, func(p *Proposal) {
		p.State, p.AppliedAt, p.Result, p.ChangeIDs = StateApplied, &now, "done", []string{"rs-1", "rs-2"}
	})
	if err != nil || up.State != StateApplied || len(up.ChangeIDs) != 2 || up.Result != "done" || up.AppliedAt == nil {
		t.Fatalf("apply: %+v err=%v", up, err)
	}
	// Decided: the same change can be proposed again.
	c, existing, err := s.Create(ctx, mk("c1", "shop/Deployment/cart", "bot", t0.Add(3*time.Minute)))
	if err != nil || existing {
		t.Fatalf("re-propose after applied: existing=%v err=%v", existing, err)
	}

	// Filters.
	list := func(f Filter) int {
		rows, err := s.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	if n := list(Filter{}); n != 3 {
		t.Fatalf("all: %d", n)
	}
	if n := list(Filter{Clusters: []string{"c1", "alias-of-c1"}}); n != 2 {
		t.Fatalf("by cluster: %d", n)
	}
	if n := list(Filter{States: []string{StateProposed, StateApproved, StateApplying}}); n != 2 {
		t.Fatalf("open: %d", n)
	}
	if n := list(Filter{States: []string{StateApplied}, Kind: KindRightsizingApply, CreatedBy: "bot"}); n != 1 {
		t.Fatalf("applied by bot: %d", n)
	}
	if n := list(Filter{Kind: KindSilenceCreate}); n != 0 {
		t.Fatalf("other kind: %d", n)
	}
	if n := list(Filter{Limit: 1}); n != 1 {
		t.Fatalf("limit: %d", n)
	}
	rows, _ := s.List(ctx, Filter{})
	if rows[0].ID != c.ID {
		t.Fatal("newest first")
	}

	if n, err := s.CountSince(ctx, "bot", t0.Add(time.Minute)); err != nil || n != 2 {
		t.Fatalf("count since: %d %v", n, err)
	}

	// Sweep: an undecided proposal past its expiry, and an approved
	// cluster change the operator never picked up.
	if _, err := s.Update(ctx, b.ID, []string{StateProposed}, func(p *Proposal) {
		p.State, p.DecidedAt = StateApproved, &now
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get(ctx, b.ID); p.State != StateApproved {
		t.Fatalf("swept too early: %s", p.State)
	}
	if err := s.Sweep(ctx, t0.Add(TTL+4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get(ctx, b.ID); p.State != StateFailed || p.Result == "" {
		t.Fatalf("operator timeout: %s %q", p.State, p.Result)
	}
	if p, _ := s.Get(ctx, c.ID); p.State != StateExpired {
		t.Fatalf("expiry: %s", p.State)
	}
	if p, _ := s.Get(ctx, a.ID); p.State != StateApplied {
		t.Fatalf("an applied proposal was swept: %s", p.State)
	}

	// Concurrent decisions on one proposal: exactly one wins.
	d, _, err := s.Create(ctx, mk("c3", "shop/Deployment/cart", "bot", t0))
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins int
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Update(ctx, d.ID, []string{StateProposed}, func(p *Proposal) { p.State = StateApproved }); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("concurrent approvals: %d winners", wins)
	}
}

func TestMemoryStore(t *testing.T) { storeSuite(t, NewMemoryStore()) }

func TestParseWorkload(t *testing.T) {
	for in, want := range map[string]string{
		"shop/Deployment/cart":      "shop/Deployment/cart",
		"shop/statefulset/db":       "shop/StatefulSet/db",
		" shop/DEPLOYMENT/cart.v2 ": "shop/Deployment/cart.v2",
	} {
		w, err := ParseWorkload(in)
		if err != nil || w.String() != want {
			t.Errorf("%q: got %q err=%v", in, w.String(), err)
		}
	}
	for _, in := range []string{"", "cart", "shop/cart", "shop/Job/x", "Shop/Deployment/cart", "shop/Deployment/-x", "a/b/c/d", "shop.x/Deployment/cart"} {
		if _, err := ParseWorkload(in); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
}

func TestProtectedAndMatchAny(t *testing.T) {
	if !Protected("kube-system", DefaultProtectedNamespaces) || Protected("shop", DefaultProtectedNamespaces) {
		t.Fatal("default protected list")
	}
	if !Protected("payments-eu", []string{"payments-*"}) || Protected("pay", []string{"payments-*"}) {
		t.Fatal("protected glob")
	}
	if !MatchAny("anything", nil) || !MatchAny("staging-a", []string{"prod", "staging-*"}) || MatchAny("dev", []string{"prod", "staging-*"}) {
		t.Fatal("MatchAny")
	}
}

func TestSummaryFormatting(t *testing.T) {
	got := summarize(Workload{"shop", "Deployment", "cart"}, []Change{
		{Container: "app", CPUFromCores: 2, CPUToCores: 0.25, MemFromBytes: 3 << 29, MemToBytes: 512 << 20},
	}, 123.4)
	want := "shop/Deployment/cart · app: cpu 2 cores to 250m, memory 1.5Gi to 512Mi · saves about $123 a month"
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	if riskFor([]Change{{Confidence: "high"}, {Confidence: "medium"}}) != "medium" || riskFor([]Change{{Confidence: "low"}}) != "high" || riskFor([]Change{{Confidence: "high"}}) != "low" {
		t.Fatal("riskFor")
	}
}
