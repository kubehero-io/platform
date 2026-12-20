// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// Package tokens manages API tokens that live in Postgres instead of
// the install-time Secret: they have a name, a role, an expiry and,
// for agents, scopes. Only the SHA-256 of a token is stored; the
// secret is shown once, when it is created.
package tokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kubehero-io/platform/services/control-plane/internal/auth"
)

var (
	ErrNotFound  = errors.New("token not found")
	ErrNameTaken = errors.New("a live token with that name already exists")
)

const (
	// MaxAgentLifetime bounds agent tokens: an agent credential that
	// never expires is the one nobody remembers to revoke.
	MaxAgentLifetime     = 90 * 24 * time.Hour
	DefaultAgentLifetime = 30 * 24 * time.Hour
	// MaxLifetime bounds every other managed token.
	MaxLifetime = 366 * 24 * time.Hour
	maxScopes   = 64
)

// Token is a stored token (never the secret).
type Token struct {
	ID         string
	Name       string
	Role       auth.Role
	Hash       string
	Scopes     auth.Scopes
	CreatedBy  string
	CreatedAt  time.Time
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
}

// Live reports whether the token authenticates at `now`.
func (t *Token) Live(now time.Time) bool {
	if t.RevokedAt != nil {
		return false
	}
	return t.ExpiresAt == nil || now.Before(*t.ExpiresAt)
}

// Store persists tokens.
type Store interface {
	Create(ctx context.Context, t *Token) error
	GetByHash(ctx context.Context, hash string) (*Token, error)
	List(ctx context.Context) ([]*Token, error)
	// Revoke marks the token (addressed by id or live name) revoked.
	Revoke(ctx context.Context, idOrName string, at time.Time) (*Token, error)
	Touch(ctx context.Context, id string, at time.Time) error
}

var nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$`)

// HashToken is the stored form of a secret.
func HashToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// NewSecret returns a fresh bearer token: "kh_" + 32 random bytes.
func NewSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return auth.TokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// ParseLifetime accepts Go durations ("720h") and whole days ("30d").
func ParseLifetime(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("expires_in %q: want a duration like 30d or 720h", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("expires_in %q: want a duration like 30d or 720h", s)
	}
	return d, nil
}

// Spec is a request to create a token.
type Spec struct {
	Name      string
	Role      auth.Role
	ExpiresIn string
	Scopes    auth.Scopes
}

// Build validates a spec and returns the token to store plus its
// secret. Owner tokens cannot be minted here: role grants at that
// level stay with the install-time Secret and the identity provider.
func Build(spec Spec, createdBy string, now time.Time) (*Token, string, error) {
	name := strings.TrimSpace(spec.Name)
	if !nameRE.MatchString(name) {
		return nil, "", errors.New("name must be 1-63 characters: lowercase letters, digits, '.', '_' or '-'")
	}
	if _, err := uuid.Parse(name); err == nil {
		return nil, "", errors.New("name cannot be a UUID: it would be ambiguous with a token id")
	}
	switch spec.Role {
	case auth.RoleAgent, auth.RoleViewer, auth.RoleMember, auth.RoleAuditor, auth.RoleAdmin:
	default:
		return nil, "", fmt.Errorf("role %q must be one of: agent, viewer, member, auditor, admin", spec.Role)
	}
	life, err := ParseLifetime(spec.ExpiresIn)
	if err != nil {
		return nil, "", err
	}
	if spec.Role == auth.RoleAgent {
		if life == 0 {
			life = DefaultAgentLifetime
		}
		if life > MaxAgentLifetime {
			return nil, "", fmt.Errorf("agent tokens expire within %d days", int(MaxAgentLifetime.Hours()/24))
		}
	} else {
		if life == 0 {
			life = MaxAgentLifetime
		}
		if life > MaxLifetime {
			return nil, "", fmt.Errorf("tokens expire within %d days", int(MaxLifetime.Hours()/24))
		}
	}
	scopes, err := cleanScopes(spec.Scopes)
	if err != nil {
		return nil, "", err
	}
	if spec.Role != auth.RoleAgent && (len(scopes.Clusters)+len(scopes.Namespaces)+len(scopes.Kinds)) > 0 {
		return nil, "", errors.New("scopes apply to agent tokens only")
	}
	secret, err := NewSecret()
	if err != nil {
		return nil, "", err
	}
	exp := now.Add(life)
	return &Token{
		Name: name, Role: spec.Role, Hash: HashToken(secret), Scopes: scopes,
		CreatedBy: createdBy, CreatedAt: now, ExpiresAt: &exp,
	}, secret, nil
}

func cleanScopes(in auth.Scopes) (auth.Scopes, error) {
	clean := func(what string, vals []string) ([]string, error) {
		var out []string
		for _, v := range vals {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			if len(v) > 253 {
				return nil, fmt.Errorf("%s scope %q is too long", what, v[:32])
			}
			out = append(out, v)
		}
		if len(out) > maxScopes {
			return nil, fmt.Errorf("at most %d %s scopes", maxScopes, what)
		}
		return out, nil
	}
	var (
		out auth.Scopes
		err error
	)
	if out.Clusters, err = clean("cluster", in.Clusters); err != nil {
		return out, err
	}
	if out.Namespaces, err = clean("namespace", in.Namespaces); err != nil {
		return out, err
	}
	if out.Kinds, err = clean("kind", in.Kinds); err != nil {
		return out, err
	}
	return out, nil
}

// Verifier implements auth.TokenVerifier over a Store with a short
// cache, so a busy agent does not query Postgres on every call and a
// revoked token still stops working within CacheTTL.
type Verifier struct {
	Store    Store
	CacheTTL time.Duration // default 15s
	Now      func() time.Time

	mu      sync.Mutex
	entries map[string]verdict
}

type verdict struct {
	p       auth.Principal
	ok      bool
	expires time.Time
	touched time.Time
}

const maxCached = 4096

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// Forget drops cached verdicts (called after a revoke on this replica).
func (v *Verifier) Forget() {
	v.mu.Lock()
	v.entries = nil
	v.mu.Unlock()
}

func (v *Verifier) VerifyToken(ctx context.Context, secret string) (auth.Principal, bool, error) {
	if !strings.HasPrefix(secret, auth.TokenPrefix) {
		return auth.Principal{}, false, nil
	}
	hash := HashToken(secret)
	now := v.now()
	v.mu.Lock()
	if e, found := v.entries[hash]; found && now.Before(e.expires) {
		v.mu.Unlock()
		return e.p, e.ok, nil
	}
	v.mu.Unlock()

	t, err := v.Store.GetByHash(ctx, hash)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return auth.Principal{}, false, err
	}
	var (
		p  auth.Principal
		ok bool
	)
	if t != nil && t.Live(now) {
		ok = true
		p = auth.Principal{Sub: "token:" + t.Name, Name: t.Name, Role: t.Role, Scopes: t.Scopes, Via: auth.ViaToken}
		// Best effort: last-used is informational.
		_ = v.Store.Touch(ctx, t.ID, now)
	}
	ttl := v.CacheTTL
	if ttl <= 0 {
		ttl = 15 * time.Second
	}
	exp := now.Add(ttl)
	if ok && t.ExpiresAt != nil && t.ExpiresAt.Before(exp) {
		exp = *t.ExpiresAt
	}
	v.mu.Lock()
	if v.entries == nil || len(v.entries) >= maxCached {
		v.entries = map[string]verdict{}
	}
	v.entries[hash] = verdict{p: p, ok: ok, expires: exp}
	v.mu.Unlock()
	return p, ok, nil
}
