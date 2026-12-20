// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package tokens

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"connectrpc.com/connect"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
	"github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1/kuberov1connect"
	"github.com/kubehero-io/platform/services/control-plane/internal/auth"
	"github.com/kubehero-io/platform/services/control-plane/internal/clusters"
)

// Auditor records token changes (store.AuditStore, narrowed).
type Auditor interface {
	Record(ctx context.Context, action, targetKind, targetName, outcome string, payload []byte) error
}

// Service implements kuberov1connect.TokenServiceHandler. Every RPC is
// admin only: a token is a credential, and an agent must never be able
// to mint or revoke one.
type Service struct {
	Store    Store // nil = no Postgres; every RPC fails with FailedPrecondition
	Verifier *Verifier
	Audit    Auditor
	Now      func() time.Time
}

var _ kuberov1connect.TokenServiceHandler = (*Service)(nil)

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) guard(ctx context.Context) error {
	if err := auth.Require(ctx, auth.RoleAdmin); err != nil {
		return err
	}
	if err := clusters.RequireFleet(ctx); err != nil {
		return err
	}
	if s.Store == nil {
		return connect.NewError(connect.CodeFailedPrecondition,
			errors.New("managed tokens need Postgres (DATABASE_URL is not set)"))
	}
	return nil
}

func actor(ctx context.Context) string {
	p := auth.PrincipalFromContext(ctx)
	switch {
	case p.Email != "":
		return p.Email
	case p.Name != "":
		return p.Name
	case p.Sub != "":
		return p.Sub
	}
	return string(p.Role)
}

func ts(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func toProto(t *Token) *kuberov1.ApiToken {
	return &kuberov1.ApiToken{
		Id: t.ID, Name: t.Name, Role: string(t.Role), CreatedBy: t.CreatedBy,
		CreatedAt: ts(&t.CreatedAt), ExpiresAt: ts(t.ExpiresAt), RevokedAt: ts(t.RevokedAt),
		LastUsedAt: ts(t.LastUsedAt),
		Clusters:   t.Scopes.Clusters, Namespaces: t.Scopes.Namespaces, Kinds: t.Scopes.Kinds,
	}
}

func (s *Service) audit(ctx context.Context, action string, t *Token) {
	if s.Audit == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"role": t.Role, "expires_at": ts(t.ExpiresAt), "scopes": t.Scopes, "by": actor(ctx),
	})
	_ = s.Audit.Record(ctx, action, "ApiToken", t.Name, "success", payload)
}

func (s *Service) CreateToken(ctx context.Context, req *connect.Request[kuberov1.CreateTokenRequest]) (*connect.Response[kuberov1.CreateTokenResponse], error) {
	if err := s.guard(ctx); err != nil {
		return nil, err
	}
	m := req.Msg
	t, secret, err := Build(Spec{
		Name: m.GetName(), Role: auth.Role(m.GetRole()), ExpiresIn: m.GetExpiresIn(),
		Scopes: auth.Scopes{Clusters: m.GetClusters(), Namespaces: m.GetNamespaces(), Kinds: m.GetKinds()},
	}, actor(ctx), s.now())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if err := s.Store.Create(ctx, t); err != nil {
		if errors.Is(err, ErrNameTaken) {
			return nil, connect.NewError(connect.CodeAlreadyExists, err)
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	s.audit(ctx, "token.create", t)
	return connect.NewResponse(&kuberov1.CreateTokenResponse{Token: toProto(t), Secret: secret}), nil
}

func (s *Service) ListTokens(ctx context.Context, _ *connect.Request[kuberov1.ListTokensRequest]) (*connect.Response[kuberov1.ListTokensResponse], error) {
	if err := s.guard(ctx); err != nil {
		return nil, err
	}
	rows, err := s.Store.List(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	out := make([]*kuberov1.ApiToken, 0, len(rows))
	for _, t := range rows {
		out = append(out, toProto(t))
	}
	return connect.NewResponse(&kuberov1.ListTokensResponse{Tokens: out}), nil
}

func (s *Service) RevokeToken(ctx context.Context, req *connect.Request[kuberov1.RevokeTokenRequest]) (*connect.Response[kuberov1.RevokeTokenResponse], error) {
	if err := s.guard(ctx); err != nil {
		return nil, err
	}
	t, err := s.Store.Revoke(ctx, req.Msg.GetId(), s.now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, connect.NewError(connect.CodeNotFound, err)
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if s.Verifier != nil {
		s.Verifier.Forget()
	}
	s.audit(ctx, "token.revoke", t)
	return connect.NewResponse(&kuberov1.RevokeTokenResponse{Token: toProto(t)}), nil
}
