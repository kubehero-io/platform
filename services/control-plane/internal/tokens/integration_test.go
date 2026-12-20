// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

//go:build integration

package tokens

import (
	"context"
	"errors"
	"testing"

	"github.com/kubehero-io/platform/services/control-plane/internal/auth"
	"github.com/kubehero-io/platform/services/control-plane/internal/pgtest"
)

func TestPGStore(t *testing.T) {
	store := &PGStore{DB: pgtest.Open(t, "tokens_store")}
	ctx := context.Background()
	tok, secret, err := Build(Spec{Name: "bot", Role: auth.RoleAgent, Scopes: auth.Scopes{
		Clusters: []string{"c1"}, Namespaces: []string{"shop", "staging-*"}, Kinds: []string{"rightsizing.apply"},
	}}, "alice", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(ctx, tok); err != nil || tok.ID == "" {
		t.Fatalf("create: id=%q err=%v", tok.ID, err)
	}
	dup, _, _ := Build(Spec{Name: "bot", Role: auth.RoleViewer}, "alice", t0)
	if err := store.Create(ctx, dup); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("want ErrNameTaken, got %v", err)
	}
	got, err := store.GetByHash(ctx, HashToken(secret))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "bot" || got.Role != auth.RoleAgent || got.CreatedBy != "alice" || len(got.Scopes.Namespaces) != 2 ||
		got.Scopes.Clusters[0] != "c1" || got.Scopes.Kinds[0] != "rightsizing.apply" || !got.ExpiresAt.Equal(*tok.ExpiresAt) || !got.Live(t0) {
		t.Fatalf("round trip: %+v", got)
	}
	if _, err := store.GetByHash(ctx, HashToken("kh_nope")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown hash: %v", err)
	}
	if err := store.Touch(ctx, got.ID, t0); err != nil {
		t.Fatal(err)
	}
	list, err := store.List(ctx)
	if err != nil || len(list) != 1 || list[0].LastUsedAt == nil {
		t.Fatalf("list: %d err=%v", len(list), err)
	}
	// Revoke by name, then the name is free again; revoke by id works too.
	rev, err := store.Revoke(ctx, "bot", t0)
	if err != nil || rev.RevokedAt == nil || rev.Live(t0) {
		t.Fatalf("revoke: %+v err=%v", rev, err)
	}
	if _, err := store.Revoke(ctx, "bot", t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
	if err := store.Create(ctx, dup); err != nil {
		t.Fatalf("reuse a revoked name: %v", err)
	}
	if _, err := store.Revoke(ctx, dup.ID, t0); err != nil {
		t.Fatalf("revoke by id: %v", err)
	}
	if _, err := store.Revoke(ctx, "not-a-uuid-or-name", t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}
