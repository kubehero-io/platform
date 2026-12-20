// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package tokens

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
	"github.com/kubehero-io/platform/services/control-plane/internal/auth"
)

var t0 = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

func TestBuild(t *testing.T) {
	tok, secret, err := Build(Spec{Name: "finops-bot", Role: auth.RoleAgent, Scopes: auth.Scopes{Namespaces: []string{" shop ", ""}}}, "alice", t0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, auth.TokenPrefix) || len(secret) < 40 {
		t.Fatalf("secret shape: %d chars", len(secret))
	}
	if tok.Hash != HashToken(secret) || strings.Contains(tok.Hash, secret) || len(tok.Hash) != 64 {
		t.Fatal("only the SHA-256 is stored")
	}
	if !tok.ExpiresAt.Equal(t0.Add(DefaultAgentLifetime)) {
		t.Fatalf("agent default expiry: %s", tok.ExpiresAt)
	}
	if len(tok.Scopes.Namespaces) != 1 || tok.Scopes.Namespaces[0] != "shop" {
		t.Fatalf("scopes: %+v", tok.Scopes)
	}
	_, other, _ := Build(Spec{Name: "finops-bot", Role: auth.RoleAgent}, "alice", t0)
	if other == secret {
		t.Fatal("secrets must be random")
	}

	bad := []Spec{
		{Name: "", Role: auth.RoleAgent},
		{Name: "Has Spaces", Role: auth.RoleAgent},
		{Name: "-lead", Role: auth.RoleAgent},
		{Name: "ok", Role: auth.RoleOwner},                                                 // owner cannot be minted
		{Name: "ok", Role: "root"},                                                         // unknown role
		{Name: "ok", Role: auth.RoleAgent, ExpiresIn: "91d"},                               // agent tokens are short-lived
		{Name: "ok", Role: auth.RoleAdmin, ExpiresIn: "400d"},                              // nothing lives forever
		{Name: "ok", Role: auth.RoleAgent, ExpiresIn: "-5h"},                               // nonsense
		{Name: "ok", Role: auth.RoleAgent, ExpiresIn: "forever"},                           // nonsense
		{Name: "ok", Role: auth.RoleMember, Scopes: auth.Scopes{Clusters: []string{"c1"}}}, // scopes are agent-only
	}
	for _, s := range bad {
		if _, _, err := Build(s, "alice", t0); err == nil {
			t.Errorf("Build(%+v): want an error", s)
		}
	}
	if tok, _, err := Build(Spec{Name: "ci", Role: auth.RoleMember, ExpiresIn: "365d"}, "alice", t0); err != nil || !tok.ExpiresAt.Equal(t0.Add(365*24*time.Hour)) {
		t.Fatalf("member 365d: %v", err)
	}
}

func TestVerifier(t *testing.T) {
	store := NewMemoryStore()
	now := t0
	v := &Verifier{Store: store, Now: func() time.Time { return now }}
	ctx := context.Background()

	tok, secret, _ := Build(Spec{Name: "bot", Role: auth.RoleAgent, ExpiresIn: "1h", Scopes: auth.Scopes{Namespaces: []string{"shop"}}}, "alice", now)
	if err := store.Create(ctx, tok); err != nil {
		t.Fatal(err)
	}
	p, ok, err := v.VerifyToken(ctx, secret)
	if err != nil || !ok {
		t.Fatalf("live token: ok=%v err=%v", ok, err)
	}
	if p.Role != auth.RoleAgent || p.Name != "bot" || p.Sub != "token:bot" || len(p.Scopes.Namespaces) != 1 || p.ClusterID != "" {
		t.Fatalf("principal: %+v", p)
	}
	for _, bad := range []string{"", "kh_", "kh_nope", secret + "x", strings.TrimPrefix(secret, "kh_"), tok.Hash, "kh_" + tok.Hash} {
		if _, ok, _ := v.VerifyToken(ctx, bad); ok {
			t.Fatalf("%q must not verify", bad)
		}
	}

	// A revoked token stops working once the cache entry ages out, or
	// at once on the replica that revoked it.
	if _, err := store.Revoke(ctx, "bot", now); err != nil {
		t.Fatal(err)
	}
	v.Forget()
	if _, ok, _ := v.VerifyToken(ctx, secret); ok {
		t.Fatal("revoked token verified after Forget")
	}

	tok2, secret2, _ := Build(Spec{Name: "bot", Role: auth.RoleAgent, ExpiresIn: "1h"}, "alice", now)
	if err := store.Create(ctx, tok2); err != nil {
		t.Fatalf("a revoked name can be reused: %v", err)
	}
	if _, ok, _ := v.VerifyToken(ctx, secret2); !ok {
		t.Fatal("second token")
	}
	if _, err := store.Revoke(ctx, "bot", now); err != nil {
		t.Fatal(err)
	}
	// Another replica: no Forget. The cached verdict lasts 15s at most.
	now = now.Add(16 * time.Second)
	if _, ok, _ := v.VerifyToken(ctx, secret2); ok {
		t.Fatal("revoked token still verified after the cache TTL")
	}

	// Expiry is enforced even while the verdict is cached.
	tok3, secret3, _ := Build(Spec{Name: "short", Role: auth.RoleViewer, ExpiresIn: "10s"}, "alice", now)
	_ = store.Create(ctx, tok3)
	if _, ok, _ := v.VerifyToken(ctx, secret3); !ok {
		t.Fatal("short token")
	}
	now = now.Add(11 * time.Second)
	if _, ok, _ := v.VerifyToken(ctx, secret3); ok {
		t.Fatal("expired token verified from cache")
	}
}

func TestStoreNameUniqueness(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	a, _, _ := Build(Spec{Name: "bot", Role: auth.RoleAgent}, "alice", t0)
	b, _, _ := Build(Spec{Name: "bot", Role: auth.RoleAgent}, "alice", t0)
	if err := store.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(ctx, b); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("want ErrNameTaken, got %v", err)
	}
	if _, err := store.Revoke(ctx, "missing", t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

type recorder struct{ actions []string }

func (r *recorder) Record(_ context.Context, action, _, name, _ string, payload []byte) error {
	r.actions = append(r.actions, action+":"+name)
	if strings.Contains(string(payload), "kh_") {
		panic("a token secret reached the audit log")
	}
	return nil
}

func TestServiceIsAdminOnly(t *testing.T) {
	rec := &recorder{}
	store := NewMemoryStore()
	svc := &Service{Store: store, Verifier: &Verifier{Store: store}, Audit: rec, Now: func() time.Time { return t0 }}
	as := func(r auth.Role) context.Context {
		return auth.WithPrincipal(context.Background(), auth.Principal{Sub: "u", Name: "caller", Role: r})
	}
	create := connect.NewRequest(&kuberov1.CreateTokenRequest{Name: "bot", Role: "agent", Namespaces: []string{"shop"}})

	for _, r := range []auth.Role{auth.RoleAnonymous, auth.RoleViewer, auth.RoleAuditor, auth.RoleAgent, auth.RoleMember} {
		if _, err := svc.CreateToken(as(r), create); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("create as %s: %v", r, err)
		}
		if _, err := svc.ListTokens(as(r), connect.NewRequest(&kuberov1.ListTokensRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("list as %s: %v", r, err)
		}
		if _, err := svc.RevokeToken(as(r), connect.NewRequest(&kuberov1.RevokeTokenRequest{Id: "bot"})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("revoke as %s: %v", r, err)
		}
	}
	// A cluster credential is not an admin of the fleet.
	cluster := auth.WithPrincipal(context.Background(), auth.Principal{Sub: "cluster:c1", Role: auth.RoleAdmin, ClusterID: "c1"})
	if _, err := svc.CreateToken(cluster, create); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("create as a cluster credential: %v", err)
	}

	resp, err := svc.CreateToken(as(auth.RoleAdmin), create)
	if err != nil {
		t.Fatal(err)
	}
	secret := resp.Msg.GetSecret()
	if !strings.HasPrefix(secret, "kh_") || resp.Msg.GetToken().GetRole() != "agent" || resp.Msg.GetToken().GetExpiresAt() == "" {
		t.Fatalf("create response: %+v", resp.Msg.GetToken())
	}
	if _, err := svc.CreateToken(as(auth.RoleAdmin), create); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := svc.CreateToken(as(auth.RoleAdmin), connect.NewRequest(&kuberov1.CreateTokenRequest{Name: "root", Role: "owner"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("owner token: %v", err)
	}
	// The secret is never returned again.
	list, _ := svc.ListTokens(as(auth.RoleAdmin), connect.NewRequest(&kuberov1.ListTokensRequest{}))
	if len(list.Msg.GetTokens()) != 1 || strings.Contains(list.Msg.String(), secret) {
		t.Fatal("list must not contain the secret")
	}
	if _, ok, _ := svc.Verifier.VerifyToken(context.Background(), secret); !ok {
		t.Fatal("new token should verify")
	}
	if _, err := svc.RevokeToken(as(auth.RoleAdmin), connect.NewRequest(&kuberov1.RevokeTokenRequest{Id: "bot"})); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := svc.Verifier.VerifyToken(context.Background(), secret); ok {
		t.Fatal("revoked token still verifies")
	}
	if strings.Join(rec.actions, ",") != "token.create:bot,token.revoke:bot" {
		t.Fatalf("audit: %v", rec.actions)
	}

	// Without Postgres every RPC explains itself.
	none := &Service{}
	if _, err := none.CreateToken(as(auth.RoleAdmin), create); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("no store: %v", err)
	}
}

// One revoke call touches one token: a UUID addresses an id, anything
// else a name, and a name can never be a UUID.
func TestRevokeAddressesOneToken(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	if _, _, err := Build(Spec{Name: "3f0c2a9e-1b7d-4c55-9a10-6d2e8f4b7c31", Role: auth.RoleViewer}, "alice", now); err == nil {
		t.Fatal("a UUID-shaped name must be refused")
	}
	st := NewMemoryStore()
	ctx := context.Background()
	a, _, err := Build(Spec{Name: "ci", Role: auth.RoleViewer}, "alice", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Revoke(ctx, a.ID, now); err != nil {
		t.Fatalf("revoke by id: %v", err)
	}
	b, _, _ := Build(Spec{Name: "bot", Role: auth.RoleViewer}, "alice", now)
	if err := st.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Revoke(ctx, "bot", now); err != nil {
		t.Fatalf("revoke by name: %v", err)
	}
	if _, err := st.Revoke(ctx, "bot", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke: want ErrNotFound, got %v", err)
	}
}
