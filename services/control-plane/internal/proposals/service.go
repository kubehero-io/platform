// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package proposals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
	"github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1/kuberov1connect"
	"github.com/kubehero-io/platform/services/control-plane/internal/auth"
	"github.com/kubehero-io/platform/services/control-plane/internal/clusters"
	"github.com/kubehero-io/platform/services/control-plane/internal/store"
)

// Recommender is where measured sizes come from (cost.Service). A
// proposal never carries sizes of its own.
type Recommender interface {
	ListRightsizing(context.Context, *connect.Request[kuberov1.ListRightsizingRequest]) (*connect.Response[kuberov1.ListRightsizingResponse], error)
}

// AlertAdmin is the slice of alerts.Service that approved alert
// proposals are applied through.
type AlertAdmin interface {
	ListAlertRules(context.Context, *connect.Request[kuberov1.ListAlertRulesRequest]) (*connect.Response[kuberov1.ListAlertRulesResponse], error)
	TestAlertRule(context.Context, *connect.Request[kuberov1.TestAlertRuleRequest]) (*connect.Response[kuberov1.TestAlertRuleResponse], error)
	UpsertAlertRule(context.Context, *connect.Request[kuberov1.UpsertAlertRuleRequest]) (*connect.Response[kuberov1.UpsertAlertRuleResponse], error)
	CreateSilence(context.Context, *connect.Request[kuberov1.CreateSilenceRequest]) (*connect.Response[kuberov1.CreateSilenceResponse], error)
}

// Service implements ProposalService and ActionService.
type Service struct {
	// Enabled is KUBEHERO_AGENT_ACTIONS. When false, proposals are
	// refused and the operator is handed no actions; the policy mirror
	// and arm requests keep working.
	Enabled bool
	Store   Store
	Recs    Recommender
	Alerts  AlertAdmin
	Audit   store.AuditStore
	// Policies is the policy mirror; nil without Postgres.
	Policies store.PolicySyncer
	Clusters *clusters.Resolver
	// Protected namespaces can never be a target.
	Protected []string
	// RatePerHour bounds proposals per author; default 60.
	RatePerHour int
	Now         func() time.Time
	Log         *slog.Logger
}

var (
	_ kuberov1connect.ProposalServiceHandler = (*Service)(nil)
	_ kuberov1connect.ActionServiceHandler   = (*Service)(nil)
)

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) protected() []string {
	if len(s.Protected) > 0 {
		return s.Protected
	}
	return DefaultProtectedNamespaces
}

func (s *Service) enabled() error {
	if !s.Enabled {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New(
			"agent actions are switched off on this control plane (set agents.enabled=true in the Helm values)"))
	}
	return nil
}

func invalid(format string, a ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, a...))
}

func denied(format string, a ...any) error {
	return connect.NewError(connect.CodePermissionDenied, fmt.Errorf(format, a...))
}

// msgOf is an error's text without the Connect code prefix.
func msgOf(err error) string {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Message()
	}
	return err.Error()
}

func storeErr(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, ErrState):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewError(connect.CodeInternal, err)
}

// Actor is the identity recorded on proposals and audit rows: a
// managed token's name, an OIDC email, or an API key's short hash.
func Actor(ctx context.Context) string {
	p := auth.PrincipalFromContext(ctx)
	switch {
	case p.Name != "":
		return p.Name
	case p.Email != "":
		return p.Email
	case p.Sub != "":
		return p.Sub
	}
	return string(p.Role)
}

func ts(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func tsp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return ts(*t)
}

func toProto(p *Proposal) *kuberov1.Proposal {
	out := &kuberov1.Proposal{
		Id: p.ID, ClusterId: p.Cluster, Kind: p.Kind, Target: p.Target, ParamsJson: string(p.Params),
		Rationale: p.Rationale, ExpectedMonthlyUsd: p.ExpectedMonthlyUSD, Risk: p.Risk, State: p.State,
		CreatedBy: p.CreatedBy, CreatedByRole: p.CreatedByRole, CreatedAt: ts(p.CreatedAt), ExpiresAt: ts(p.ExpiresAt),
		DecidedBy: p.DecidedBy, DecidedVia: p.DecidedVia, DecidedAt: tsp(p.DecidedAt), DecisionReason: p.DecisionReason,
		AppliedAt: tsp(p.AppliedAt), Result: p.Result, ChangeIds: p.ChangeIDs, Summary: p.Summary,
	}
	for _, e := range p.Evidence {
		out.Evidence = append(out.Evidence, &kuberov1.ProposalEvidence{Type: e.Type, Ref: e.Ref, Note: e.Note})
	}
	for _, c := range p.Changes {
		out.Changes = append(out.Changes, &kuberov1.ProposalChange{
			Container: c.Container, CpuRequestFromCores: c.CPUFromCores, CpuRequestToCores: c.CPUToCores,
			MemRequestFromBytes: c.MemFromBytes, MemRequestToBytes: c.MemToBytes,
			SavingsUsdMonth: c.SavingsUSDMonth, Confidence: c.Confidence, Direction: c.Direction,
		})
	}
	return out
}

func (s *Service) audit(ctx context.Context, action string, p *Proposal, outcome string, extra map[string]any) {
	if s.Audit == nil {
		return
	}
	payload := map[string]any{
		"proposal_id": p.ID, "cluster": p.Cluster, "kind": p.Kind, "state": p.State,
		"created_by": p.CreatedBy, "summary": p.Summary,
	}
	for k, v := range extra {
		payload[k] = v
	}
	b, _ := json.Marshal(payload)
	org := "default"
	e := &store.AuditEntry{
		At: s.now(), OrgID: &org, ActorSub: Actor(ctx), ActorEmail: auth.PrincipalFromContext(ctx).Email,
		Action: action, TargetKind: "Proposal", TargetName: p.Target, Payload: b, Outcome: outcome,
	}
	if p.Cluster != "" {
		c := p.Cluster
		e.ClusterID = &c
	}
	if _, err := s.Audit.Append(ctx, e); err != nil && s.Log != nil {
		s.Log.Warn("proposal audit write failed", "action", action, "proposal", p.ID, "err", err)
	}
}

var evidenceTypes = map[string]bool{"recommendation": true, "alert": true, "logql": true, "anomaly": true, "note": true}

// ─── CreateProposal ───────────────────────────────────────────────────

func (s *Service) CreateProposal(ctx context.Context, req *connect.Request[kuberov1.CreateProposalRequest]) (*connect.Response[kuberov1.CreateProposalResponse], error) {
	if err := auth.CanPropose(ctx); err != nil {
		return nil, err
	}
	if err := clusters.RequireFleet(ctx); err != nil {
		return nil, err
	}
	if err := s.enabled(); err != nil {
		return nil, err
	}
	m := req.Msg
	who := auth.PrincipalFromContext(ctx)
	now := s.now()

	p := &Proposal{
		Cluster: strings.TrimSpace(m.GetClusterId()), Kind: strings.TrimSpace(m.GetKind()),
		Target: strings.TrimSpace(m.GetTarget()), Params: json.RawMessage(m.GetParamsJson()),
		Rationale: strings.TrimSpace(m.GetRationale()), State: StateProposed,
		CreatedBy: Actor(ctx), CreatedByRole: string(who.Role), CreatedAt: now, ExpiresAt: now.Add(TTL),
	}
	if len(p.Cluster) > 253 || len(p.Target) > 600 {
		return nil, invalid("cluster_id or target is too long")
	}
	if p.Rationale == "" {
		return nil, invalid("rationale is required: say why this change should be made")
	}
	if len(p.Rationale) > maxRationale {
		return nil, invalid("rationale is longer than %d characters", maxRationale)
	}
	if len(p.Params) > maxParams {
		return nil, invalid("params_json is larger than %d bytes", maxParams)
	}
	if len(m.GetEvidence()) > maxEvidence {
		return nil, invalid("at most %d evidence items", maxEvidence)
	}
	for _, e := range m.GetEvidence() {
		t := strings.TrimSpace(e.GetType())
		if !evidenceTypes[t] {
			return nil, invalid("evidence type %q must be one of: recommendation, alert, logql, anomaly, note", t)
		}
		if len(e.GetRef()) > 2000 || len(e.GetNote()) > 2000 {
			return nil, invalid("evidence ref or note is too long")
		}
		p.Evidence = append(p.Evidence, Evidence{Type: t, Ref: strings.TrimSpace(e.GetRef()), Note: strings.TrimSpace(e.GetNote())})
	}

	// A managed token's scopes narrow what it may propose.
	if !MatchAny(p.Kind, who.Scopes.Kinds) {
		return nil, denied("this token may not file %q proposals", p.Kind)
	}
	if !MatchAny(p.Cluster, who.Scopes.Clusters) {
		return nil, denied("this token may not file proposals for cluster %q", p.Cluster)
	}

	// A token narrowed to namespaces or clusters may only file kinds
	// that stay inside them: an alert rule or a silence reaches across
	// the whole fleet, whatever cluster the proposal names.
	if (len(who.Scopes.Namespaces) > 0 || len(who.Scopes.Clusters) > 0) && p.Kind != KindRightsizingApply {
		return nil, denied("this token is limited to namespaces or clusters and may only file %s proposals", KindRightsizingApply)
	}

	var err error
	switch p.Kind {
	case KindRightsizingApply:
		err = s.buildRightsizing(ctx, p, who.Scopes.Namespaces)
	case KindAlertRuleUpsert:
		err = s.buildAlertRule(ctx, p)
	case KindSilenceCreate:
		err = s.buildSilence(p)
	default:
		err = invalid("kind %q must be one of: %s, %s, %s", p.Kind, KindRightsizingApply, KindAlertRuleUpsert, KindSilenceCreate)
	}
	if err != nil {
		return nil, err
	}

	limit := s.RatePerHour
	if limit <= 0 {
		limit = 60
	}
	n, err := s.Store.CountSince(ctx, p.CreatedBy, now.Add(-time.Hour))
	if err != nil {
		return nil, storeErr(err)
	}
	if n >= limit {
		return nil, connect.NewError(connect.CodeResourceExhausted,
			fmt.Errorf("%s has filed %d proposals in the last hour (limit %d); try again later", p.CreatedBy, n, limit))
	}

	saved, existing, err := s.Store.Create(ctx, p)
	if err != nil {
		return nil, storeErr(err)
	}
	if !existing {
		s.audit(ctx, "proposal.create", saved, "success", nil)
	}
	return connect.NewResponse(&kuberov1.CreateProposalResponse{Proposal: toProto(saved), Existing: existing}), nil
}

// buildRightsizing checks the target and fills the measured change.
func (s *Service) buildRightsizing(ctx context.Context, p *Proposal, nsScopes []string) error {
	if p.Cluster == "" {
		return invalid("cluster_id is required for %s", KindRightsizingApply)
	}
	w, err := ParseWorkload(p.Target)
	if err != nil {
		return invalid("%v", err)
	}
	if Protected(w.Namespace, s.protected()) {
		return denied("namespace %q is protected: proposals cannot target it", w.Namespace)
	}
	if !MatchAny(w.Namespace, nsScopes) {
		return denied("this token may not file proposals for namespace %q", w.Namespace)
	}
	if !emptyParams(p.Params) {
		return invalid("%s takes no params: sizes come from KubeHero's own measurements, not from the proposal", KindRightsizingApply)
	}
	p.Params = json.RawMessage("{}")
	p.Target = w.String()
	changes, recIDs, err := s.measure(ctx, p.Cluster, w)
	if err != nil {
		return err
	}
	p.Changes = changes
	for _, c := range changes {
		p.ExpectedMonthlyUSD += c.SavingsUSDMonth
	}
	p.Risk = riskFor(changes)
	p.Summary = summarize(w, changes, p.ExpectedMonthlyUSD)
	for _, id := range recIDs {
		p.Evidence = append(p.Evidence, Evidence{Type: EvidenceMeasurement, Ref: id, Note: "measured by KubeHero"})
	}
	return nil
}

// measure returns KubeHero's current recommendation for the workload.
// Reductions only: a workload that needs MORE of anything is a human
// decision in this release, so it is refused rather than half-applied.
func (s *Service) measure(ctx context.Context, cluster string, w Workload) ([]Change, []string, error) {
	if s.Recs == nil {
		return nil, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("no recommendation source is configured"))
	}
	// Read as the system: the caller's right to propose was checked
	// above, and a scoped token still needs KubeHero's own numbers.
	sys := auth.WithPrincipal(ctx, auth.Principal{Sub: "proposals", Role: auth.RoleViewer})
	resp, err := s.Recs.ListRightsizing(sys, connect.NewRequest(&kuberov1.ListRightsizingRequest{
		ClusterId: cluster, Namespace: w.Namespace, Limit: 1000,
	}))
	if err != nil {
		return nil, nil, err
	}
	var (
		changes []Change
		ids     []string
	)
	for _, r := range resp.Msg.GetRecommendations() {
		if r.GetWorkload() != w.Name || !strings.EqualFold(r.GetWorkloadKind(), w.Kind) {
			continue
		}
		switch r.GetDirection() {
		case "downsize":
		case "upsize":
			return nil, nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"%s container %q is under-provisioned: KubeHero recommends more, not less. Scale-ups are not handled by proposals in this release",
				w, r.GetContainer()))
		default:
			continue
		}
		changes = append(changes, Change{
			Container: r.GetContainer(), CPUFromCores: r.GetCpuRequestCores(), CPUToCores: r.GetCpuRecommendedCores(),
			MemFromBytes: r.GetMemRequestBytes(), MemToBytes: r.GetMemRecommendedBytes(),
			SavingsUSDMonth: r.GetSavingsUsdMonth(), Confidence: r.GetConfidence(), Direction: r.GetDirection(),
		})
		ids = append(ids, r.GetId())
	}
	if len(changes) == 0 {
		return nil, nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"KubeHero has no current downsizing recommendation for %s in cluster %q; nothing to apply", w, cluster))
	}
	return changes, ids, nil
}

var ruleJSON = protojson.UnmarshalOptions{DiscardUnknown: false}

func (s *Service) buildAlertRule(ctx context.Context, p *Proposal) error {
	rule := &kuberov1.AlertRule{}
	if err := ruleJSON.Unmarshal(p.Params, rule); err != nil {
		return invalid("params_json must be an alert rule: %v", err)
	}
	name := strings.TrimSpace(rule.GetName())
	if name == "" {
		return invalid("the alert rule needs a name")
	}
	if p.Target == "" {
		p.Target = name
	}
	if p.Target != name {
		return invalid("target %q must equal the rule name %q", p.Target, name)
	}
	if rule.GetId() != "" {
		return invalid("leave id empty: an existing rule with the same name is updated on approval")
	}
	// A channel is where alert data is SENT. Letting a proposal set one
	// would let an agent route your alerts to an address of its choice.
	if len(rule.GetChannels()) > 0 {
		return denied("proposals cannot set notification channels; a rule keeps the channels it has, and an admin adds new ones")
	}
	if s.Alerts != nil {
		sys := auth.WithPrincipal(ctx, auth.Principal{Sub: "proposals", Role: auth.RoleMember})
		resp, err := s.Alerts.TestAlertRule(sys, connect.NewRequest(&kuberov1.TestAlertRuleRequest{Rule: rule}))
		if err != nil {
			return err
		}
		if msg := resp.Msg.GetError(); msg != "" {
			return invalid("the rule does not evaluate: %s", msg)
		}
	}
	canon, err := protojson.Marshal(rule)
	if err != nil {
		return invalid("%v", err)
	}
	p.Params = canon
	p.Risk = "low"
	p.Summary = fmt.Sprintf("alert rule %q · %s %s %s %g · severity %s",
		name, rule.GetKind(), rule.GetQuery(), rule.GetOp(), rule.GetThreshold(), orDefault(rule.GetSeverity(), "warn"))
	return nil
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func (s *Service) buildSilence(p *Proposal) error {
	var sp SilenceParams
	if err := decodeStrict(p.Params, &sp); err != nil {
		return invalid("params_json must be {\"duration\": \"2h\", \"matchers\": {...}, \"comment\": \"...\"}: %v", err)
	}
	d, err := time.ParseDuration(strings.TrimSpace(sp.Duration))
	if err != nil || d <= 0 {
		return invalid("duration %q: want a positive duration such as 30m or 2h", sp.Duration)
	}
	if d > MaxSilence {
		return invalid("a proposed silence lasts at most %s", MaxSilence)
	}
	if p.Target == "" {
		return invalid("target is required: the alert (rule) name to silence")
	}
	if sp.Matchers == nil {
		sp.Matchers = map[string]string{}
	}
	if got, ok := sp.Matchers["alertname"]; ok && got != p.Target {
		return invalid("matchers.alertname %q must equal the target %q", got, p.Target)
	}
	// Always pinned to one alert name: a proposal cannot silence everything.
	sp.Matchers["alertname"] = p.Target
	if len(sp.Matchers) > 16 || len(sp.Comment) > 1000 {
		return invalid("too many matchers or the comment is too long")
	}
	sp.Duration = d.String()
	canon, _ := json.Marshal(sp)
	p.Params = canon
	p.Risk = "medium"
	p.Summary = fmt.Sprintf("silence %q for %s", p.Target, d)
	return nil
}

// ─── reads ────────────────────────────────────────────────────────────

func (s *Service) GetProposal(ctx context.Context, req *connect.Request[kuberov1.GetProposalRequest]) (*connect.Response[kuberov1.GetProposalResponse], error) {
	if err := auth.Require(ctx, auth.RoleViewer); err != nil {
		return nil, err
	}
	if err := clusters.RequireFleet(ctx); err != nil {
		return nil, err
	}
	_ = s.Store.Sweep(ctx, s.now())
	p, err := s.Store.Get(ctx, strings.TrimSpace(req.Msg.GetId()))
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&kuberov1.GetProposalResponse{Proposal: toProto(p)}), nil
}

func (s *Service) ListProposals(ctx context.Context, req *connect.Request[kuberov1.ListProposalsRequest]) (*connect.Response[kuberov1.ListProposalsResponse], error) {
	if err := auth.Require(ctx, auth.RoleViewer); err != nil {
		return nil, err
	}
	if err := clusters.RequireFleet(ctx); err != nil {
		return nil, err
	}
	m := req.Msg
	f := Filter{Kind: strings.TrimSpace(m.GetKind()), Limit: int(m.GetLimit())}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	if c := strings.TrimSpace(m.GetClusterId()); c != "" {
		f.Clusters = s.aliases(ctx, c)
	}
	switch st := strings.TrimSpace(m.GetState()); st {
	case "":
	case "open":
		f.States = []string{StateProposed, StateApproved, StateApplying}
	case StateProposed, StateApproved, StateApplying, StateApplied, StateFailed, StateRejected, StateWithdrawn, StateExpired:
		f.States = []string{st}
	default:
		return nil, invalid("state %q is not a proposal state", st)
	}
	if by := strings.TrimSpace(m.GetCreatedBy()); by == "me" {
		f.CreatedBy = Actor(ctx)
	} else {
		f.CreatedBy = by
	}
	_ = s.Store.Sweep(ctx, s.now())
	rows, err := s.Store.List(ctx, f)
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]*kuberov1.Proposal, 0, len(rows))
	for _, p := range rows {
		out = append(out, toProto(p))
	}
	return connect.NewResponse(&kuberov1.ListProposalsResponse{Proposals: out, Enabled: s.Enabled}), nil
}

func (s *Service) aliases(ctx context.Context, cluster string) []string {
	out := []string{cluster}
	if s.Clusters != nil {
		for _, a := range s.Clusters.Snapshot(ctx).Aliases(cluster) {
			if !contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// ─── decisions ────────────────────────────────────────────────────────

// decider guards the decision RPCs: admin or above, never an agent,
// never a cluster credential.
func (s *Service) decider(ctx context.Context) error {
	if auth.PrincipalFromContext(ctx).Role == auth.RoleAgent {
		return denied("agents cannot approve or reject proposals")
	}
	if err := auth.Require(ctx, auth.RoleAdmin); err != nil {
		return err
	}
	if err := clusters.RequireFleet(ctx); err != nil {
		return err
	}
	return s.enabled()
}

func reason(r string) (string, error) {
	r = strings.TrimSpace(r)
	if len(r) > 2000 {
		return "", invalid("reason is longer than 2000 characters")
	}
	return r, nil
}

func (s *Service) ApproveProposal(ctx context.Context, req *connect.Request[kuberov1.ApproveProposalRequest]) (*connect.Response[kuberov1.ApproveProposalResponse], error) {
	if err := s.decider(ctx); err != nil {
		return nil, err
	}
	why, err := reason(req.Msg.GetReason())
	if err != nil {
		return nil, err
	}
	now := s.now()
	_ = s.Store.Sweep(ctx, now)
	id := strings.TrimSpace(req.Msg.GetId())
	cur, err := s.Store.Get(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	if cur.State != StateProposed {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			fmt.Errorf("proposal is %s; only a proposed one can be approved", cur.State))
	}

	// Sizes are re-read at approval time: what gets applied is what
	// KubeHero measures now, not what it measured when the proposal was
	// filed.
	var fresh []Change
	if cur.Kind == KindRightsizingApply {
		w, perr := ParseWorkload(cur.Target)
		if perr == nil {
			fresh, _, perr = s.measure(ctx, cur.Cluster, w)
		}
		if perr != nil {
			failed, uerr := s.Store.Update(ctx, id, []string{StateProposed}, func(p *Proposal) {
				p.State, p.Result = StateFailed, "not approved: "+msgOf(perr)
				p.DecidedBy, p.DecidedVia, p.DecidedAt = Actor(ctx), "human", &now
			})
			if uerr != nil {
				return nil, storeErr(uerr)
			}
			s.audit(ctx, "proposal.approve", failed, "error", map[string]any{"error": failed.Result})
			return nil, connect.NewError(connect.CodeFailedPrecondition,
				fmt.Errorf("the recommendation no longer holds, so the proposal was closed: %s", failed.Result))
		}
	}

	approved, err := s.Store.Update(ctx, id, []string{StateProposed}, func(p *Proposal) {
		p.State = StateApproved
		p.DecidedBy, p.DecidedVia, p.DecidedAt, p.DecisionReason = Actor(ctx), "human", &now, why
		if fresh != nil {
			if w, perr := ParseWorkload(p.Target); perr == nil {
				p.Changes, p.ExpectedMonthlyUSD = fresh, 0
				for _, c := range fresh {
					p.ExpectedMonthlyUSD += c.SavingsUSDMonth
				}
				p.Risk, p.Summary = riskFor(fresh), summarize(w, fresh, p.ExpectedMonthlyUSD)
			}
		}
	})
	if err != nil {
		return nil, storeErr(err)
	}
	s.audit(ctx, "proposal.approve", approved, "success", map[string]any{"reason": why, "via": "human"})

	if NeedsCluster(approved.Kind) {
		// The cluster's operator picks it up on its next sync.
		return connect.NewResponse(&kuberov1.ApproveProposalResponse{Proposal: toProto(approved)}), nil
	}

	// Control-plane changes are applied here, as the approving admin.
	result, applyErr := s.applyLocal(ctx, approved, now)
	final, err := s.Store.Update(ctx, id, []string{StateApproved}, func(p *Proposal) {
		if applyErr != nil {
			p.State, p.Result = StateFailed, msgOf(applyErr)
			return
		}
		p.State, p.Result, p.AppliedAt = StateApplied, result, &now
	})
	if err != nil {
		return nil, storeErr(err)
	}
	outcome := "success"
	if applyErr != nil {
		outcome = "error"
	}
	s.audit(ctx, "proposal.apply", final, outcome, map[string]any{"result": final.Result})
	return connect.NewResponse(&kuberov1.ApproveProposalResponse{Proposal: toProto(final)}), nil
}

// applyLocal makes an approved alert change through the alerts API,
// with the approver's own (admin) credentials.
func (s *Service) applyLocal(ctx context.Context, p *Proposal, now time.Time) (string, error) {
	if s.Alerts == nil {
		return "", connect.NewError(connect.CodeFailedPrecondition, errors.New("alerting is not configured"))
	}
	switch p.Kind {
	case KindAlertRuleUpsert:
		rule := &kuberov1.AlertRule{}
		if err := ruleJSON.Unmarshal(p.Params, rule); err != nil {
			return "", invalid("%v", err)
		}
		verb := "created"
		// An existing rule of that name is updated and keeps its channels.
		list, err := s.Alerts.ListAlertRules(ctx, connect.NewRequest(&kuberov1.ListAlertRulesRequest{}))
		if err != nil {
			return "", err
		}
		for _, old := range list.Msg.GetRules() {
			if old.GetName() == rule.GetName() {
				rule.Id, rule.Channels, verb = old.GetId(), old.GetChannels(), "updated"
			}
		}
		rule.Enabled = true
		resp, err := s.Alerts.UpsertAlertRule(ctx, connect.NewRequest(&kuberov1.UpsertAlertRuleRequest{Rule: rule}))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("alert rule %q %s (id %s)", rule.GetName(), verb, resp.Msg.GetRule().GetId()), nil
	case KindSilenceCreate:
		var sp SilenceParams
		if err := decodeStrict(p.Params, &sp); err != nil {
			return "", invalid("%v", err)
		}
		d, err := time.ParseDuration(sp.Duration)
		if err != nil || d <= 0 || d > MaxSilence {
			return "", invalid("duration %q is not usable", sp.Duration)
		}
		comment := strings.TrimSpace("proposal " + p.ID + " by " + p.CreatedBy + ": " + sp.Comment)
		resp, err := s.Alerts.CreateSilence(ctx, connect.NewRequest(&kuberov1.CreateSilenceRequest{Silence: &kuberov1.Silence{
			Matchers: sp.Matchers, StartsAt: ts(now), EndsAt: ts(now.Add(d)), Comment: comment,
		}}))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("silence %s until %s", resp.Msg.GetSilence().GetId(), ts(now.Add(d))), nil
	}
	return "", invalid("kind %q cannot be applied by the control plane", p.Kind)
}

func (s *Service) RejectProposal(ctx context.Context, req *connect.Request[kuberov1.RejectProposalRequest]) (*connect.Response[kuberov1.RejectProposalResponse], error) {
	if err := s.decider(ctx); err != nil {
		return nil, err
	}
	why, err := reason(req.Msg.GetReason())
	if err != nil {
		return nil, err
	}
	now := s.now()
	_ = s.Store.Sweep(ctx, now)
	p, err := s.Store.Update(ctx, strings.TrimSpace(req.Msg.GetId()), []string{StateProposed}, func(p *Proposal) {
		p.State = StateRejected
		p.DecidedBy, p.DecidedVia, p.DecidedAt, p.DecisionReason = Actor(ctx), "human", &now, why
	})
	if err != nil {
		return nil, storeErr(err)
	}
	s.audit(ctx, "proposal.reject", p, "success", map[string]any{"reason": why})
	return connect.NewResponse(&kuberov1.RejectProposalResponse{Proposal: toProto(p)}), nil
}

// WithdrawProposal lets the author (or an admin) take a proposal back
// before the operator has started on it.
func (s *Service) WithdrawProposal(ctx context.Context, req *connect.Request[kuberov1.WithdrawProposalRequest]) (*connect.Response[kuberov1.WithdrawProposalResponse], error) {
	if err := auth.CanPropose(ctx); err != nil {
		return nil, err
	}
	if err := clusters.RequireFleet(ctx); err != nil {
		return nil, err
	}
	if err := s.enabled(); err != nil {
		return nil, err
	}
	why, err := reason(req.Msg.GetReason())
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(req.Msg.GetId())
	cur, err := s.Store.Get(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	if cur.CreatedBy != Actor(ctx) && auth.Require(ctx, auth.RoleAdmin) != nil {
		return nil, denied("only the author or an admin can withdraw a proposal")
	}
	now := s.now()
	// An approved control-plane kind is being applied in the approval
	// call itself: withdrawing it then would leave a live rule or
	// silence behind a proposal that reads "withdrawn".
	from := []string{StateProposed}
	if NeedsCluster(cur.Kind) {
		from = append(from, StateApproved)
	}
	p, err := s.Store.Update(ctx, id, from, func(p *Proposal) {
		p.State, p.Result = StateWithdrawn, strings.TrimSpace("withdrawn by "+Actor(ctx)+" "+why)
		if p.DecidedAt == nil {
			p.DecidedAt = &now
		}
	})
	if err != nil {
		return nil, storeErr(err)
	}
	s.audit(ctx, "proposal.withdraw", p, "success", map[string]any{"reason": why})
	return connect.NewResponse(&kuberov1.WithdrawProposalResponse{Proposal: toProto(p)}), nil
}

// ─── operator channel ─────────────────────────────────────────────────

// operator guards the operator channel. It accepts a cluster-scoped
// enrollment token, an install-time API key with at least member (the
// chart's cluster token), or an admin. People signed in through the
// identity provider below admin, managed tokens and agents are refused:
// this channel reports what happened in a cluster, and only that
// cluster's operator knows.
func (s *Service) operator(ctx context.Context) error {
	p := auth.PrincipalFromContext(ctx)
	if p.Role == auth.RoleAgent {
		return denied("agents cannot use the operator channel")
	}
	if p.Via == auth.ViaCluster && p.ClusterID != "" {
		return nil
	}
	if auth.Require(ctx, auth.RoleAdmin) == nil {
		return nil
	}
	// The chart's cluster token is an install-time API key with the
	// member role. The credential type comes from the interceptor: an
	// identity-provider token without an email claim does not pass.
	if p.Via == auth.ViaAPIKey && auth.Require(ctx, auth.RoleMember) == nil {
		return nil
	}
	return denied("the operator channel needs a cluster credential")
}

// scope returns the cluster reference this caller may act for.
func (s *Service) scope(ctx context.Context, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	var snap *clusters.Snapshot
	if s.Clusters != nil {
		snap = s.Clusters.Snapshot(ctx)
	} else {
		snap = &clusters.Snapshot{}
	}
	ref, err := clusters.Scope(ctx, snap, requested)
	if err != nil {
		return "", err
	}
	if ref == "" {
		return "", invalid("cluster_id is required")
	}
	return ref, nil
}

func (s *Service) SyncCluster(ctx context.Context, req *connect.Request[kuberov1.SyncClusterRequest]) (*connect.Response[kuberov1.SyncClusterResponse], error) {
	if err := s.operator(ctx); err != nil {
		return nil, err
	}
	ref, err := s.scope(ctx, req.Msg.GetClusterId())
	if err != nil {
		return nil, err
	}
	now := s.now()
	resp := &kuberov1.SyncClusterResponse{PollSeconds: 30}

	if s.Policies != nil {
		obs := make([]store.ObservedPolicy, 0, len(req.Msg.GetPolicies()))
		for _, o := range req.Msg.GetPolicies() {
			switch o.GetKind() {
			case "BudgetPolicy", "CeilingPolicy", "RightsizingPolicy":
			default:
				continue
			}
			if o.GetName() == "" || len(o.GetSpecJson()) > 256<<10 {
				continue
			}
			spec := []byte(o.GetSpecJson())
			if !json.Valid(spec) {
				spec = []byte("{}")
			}
			obs = append(obs, store.ObservedPolicy{
				Kind: o.GetKind(), Namespace: o.GetNamespace(), Name: o.GetName(),
				SpecJSON: spec, Generation: o.GetGeneration(), Armed: o.GetArmed(),
			})
		}
		intents, err := s.Policies.SyncObserved(ctx, ref, obs, now)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("policy mirror: %w", err))
		}
		for _, a := range intents {
			resp.ArmIntents = append(resp.ArmIntents, &kuberov1.ArmIntent{
				Kind: a.Kind, Namespace: a.Namespace, Name: a.Name, Armed: a.Armed, Actor: a.By, Reason: a.Reason,
			})
		}
	}

	if !s.Enabled {
		return connect.NewResponse(resp), nil
	}
	if err := s.Store.Sweep(ctx, now); err != nil && s.Log != nil {
		s.Log.Warn("proposal sweep failed", "err", err)
	}
	rows, err := s.Store.List(ctx, Filter{
		Clusters: s.aliases(ctx, ref), States: []string{StateApproved, StateApplying}, Kind: KindRightsizingApply, Limit: 200,
	})
	if err != nil {
		return nil, storeErr(err)
	}
	for _, p := range rows {
		w, err := ParseWorkload(p.Target)
		if err != nil || Protected(w.Namespace, s.protected()) {
			continue
		}
		resp.Actions = append(resp.Actions, &kuberov1.ClusterAction{
			ProposalId: p.ID, Kind: p.Kind, Namespace: w.Namespace, WorkloadKind: w.Kind, Workload: w.Name,
			ApprovedBy: p.DecidedBy, ApprovedVia: p.DecidedVia, State: p.State,
		})
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) ReportAction(ctx context.Context, req *connect.Request[kuberov1.ReportActionRequest]) (*connect.Response[kuberov1.ReportActionResponse], error) {
	if err := s.operator(ctx); err != nil {
		return nil, err
	}
	ref, err := s.scope(ctx, req.Msg.GetClusterId())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	id := strings.TrimSpace(m.GetProposalId())
	cur, err := s.Store.Get(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	if !contains(s.aliases(ctx, ref), cur.Cluster) {
		return nil, denied("proposal %s belongs to another cluster", id)
	}
	if !NeedsCluster(cur.Kind) {
		return nil, invalid("proposal %s is not applied by an operator", id)
	}
	msg := strings.TrimSpace(m.GetMessage())
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	if len(m.GetChangeIds()) > 64 {
		return nil, invalid("too many change ids")
	}
	now := s.now()
	var (
		from   []string
		action string
		mut    func(*Proposal)
	)
	switch m.GetState() {
	case StateApplying:
		from, action = []string{StateApproved}, ""
		mut = func(p *Proposal) { p.State, p.Result = StateApplying, msg }
	case StateApplied:
		from, action = []string{StateApproved, StateApplying}, "proposal.apply"
		mut = func(p *Proposal) {
			p.State, p.Result, p.AppliedAt, p.ChangeIDs = StateApplied, msg, &now, m.GetChangeIds()
		}
	case StateFailed:
		from, action = []string{StateApproved, StateApplying}, "proposal.apply"
		mut = func(p *Proposal) { p.State, p.Result = StateFailed, msg }
	default:
		return nil, invalid("state %q must be applying, applied or failed", m.GetState())
	}
	p, err := s.Store.Update(ctx, id, from, mut)
	if errors.Is(err, ErrState) && cur.State == m.GetState() {
		// A repeated report of the same outcome is fine.
		return connect.NewResponse(&kuberov1.ReportActionResponse{}), nil
	}
	if err != nil {
		return nil, storeErr(err)
	}
	if action != "" {
		outcome := "success"
		if p.State == StateFailed {
			outcome = "error"
		}
		s.audit(ctx, action, p, outcome, map[string]any{"result": msg, "change_ids": p.ChangeIDs, "operator": ref})
	}
	return connect.NewResponse(&kuberov1.ReportActionResponse{}), nil
}
