// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package main

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1/kuberov1connect"
	"github.com/kubehero-io/platform/services/control-plane/internal/alerts"
	"github.com/kubehero-io/platform/services/control-plane/internal/clusters"
	"github.com/kubehero-io/platform/services/control-plane/internal/cost"
	"github.com/kubehero-io/platform/services/control-plane/internal/proposals"
	"github.com/kubehero-io/platform/services/control-plane/internal/store"
)

// wireAgents mounts the proposal gate and the operator channel.
//
// The operator channel (ActionService) is always on: it is how arming a
// policy from the dashboard reaches the cluster. Proposals are off
// unless KUBEHERO_AGENT_ACTIONS=true.
func wireAgents(mux *http.ServeMux, d wireDeps, costSvc *cost.Service, alertSvc *alerts.Service, names *clusters.Resolver) {
	enabled := os.Getenv("KUBEHERO_AGENT_ACTIONS") == "true"
	if enabled && !d.AuthRequired {
		// Without required auth, a caller with no credentials is an
		// admin, and an admin approves proposals. Fail closed.
		enabled = false
		if d.Log != nil {
			d.Log.Error("KUBEHERO_AGENT_ACTIONS=true is ignored: the control plane accepts callers without credentials " +
				"(set KUBEHERO_REQUIRE_AUTH=true). Agent actions stay off.")
		}
	}
	svc := &proposals.Service{
		Enabled:   enabled,
		Store:     proposals.NewMemoryStore(),
		Recs:      costSvc,
		Alerts:    alertSvc,
		Audit:     d.Audit,
		Clusters:  names,
		Protected: protectedNamespaces(os.Getenv("KUBEHERO_PROTECTED_NAMESPACES")),
		Log:       d.Log,
	}
	if d.PG != nil {
		svc.Store = &proposals.PGStore{DB: d.PG}
		svc.Policies = &store.PoliciesPG{DB: d.PG}
	}
	if bad := proposals.BadPatterns(svc.Protected); len(bad) > 0 && d.Log != nil {
		d.Log.Error("KUBEHERO_PROTECTED_NAMESPACES has malformed patterns; every rightsizing proposal is refused until they are fixed",
			"patterns", strings.Join(bad, ","))
	}
	mux.Handle(kuberov1connect.NewProposalServiceHandler(svc, d.Handler...))
	mux.Handle(kuberov1connect.NewActionServiceHandler(svc, d.Handler...))
	if d.Log != nil {
		d.Log.Info("agent actions wired", "proposals_enabled", svc.Enabled,
			"store", map[bool]string{true: "postgres", false: "memory"}[svc.Store.Persistent()],
			"protected_namespaces", strings.Join(svc.Protected, ","))
	}
}

// protectedNamespaces is the built-in list plus KUBEHERO_PROTECTED_NAMESPACES
// (comma-separated names or globs). The built-in entries cannot be removed.
func protectedNamespaces(extra string) []string {
	out := append([]string(nil), proposals.DefaultProtectedNamespaces...)
	seen := map[string]bool{}
	for _, n := range out {
		seen[n] = true
	}
	for _, n := range strings.Split(extra, ",") {
		if n = strings.TrimSpace(n); n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// auditRecorder adapts the audit store to the narrow interface the
// tokens service records through.
type auditRecorder struct{ store store.AuditStore }

func (a auditRecorder) Record(ctx context.Context, action, targetKind, targetName, outcome string, payload []byte) error {
	if a.store == nil {
		return nil
	}
	org := "default"
	_, err := a.store.Append(ctx, &store.AuditEntry{
		At: time.Now().UTC(), OrgID: &org, ActorSub: proposals.Actor(ctx), Action: action,
		TargetKind: targetKind, TargetName: targetName, Payload: payload, Outcome: outcome,
	})
	return err
}
