// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package proposals

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
	"github.com/kubehero-io/platform/services/control-plane/internal/auth"
	"github.com/kubehero-io/platform/services/control-plane/internal/store"
)

// ─── fakes ────────────────────────────────────────────────────────────

type fakeRecs struct {
	recs []*kuberov1.RightsizingRecommendation
	err  error
}

func (f *fakeRecs) ListRightsizing(_ context.Context, req *connect.Request[kuberov1.ListRightsizingRequest]) (*connect.Response[kuberov1.ListRightsizingResponse], error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []*kuberov1.RightsizingRecommendation
	for _, r := range f.recs {
		if r.GetNamespace() == req.Msg.GetNamespace() {
			out = append(out, r)
		}
	}
	return connect.NewResponse(&kuberov1.ListRightsizingResponse{Recommendations: out}), nil
}

func rec(ns, workload, container, direction string, cpuFrom, cpuTo, savings float64) *kuberov1.RightsizingRecommendation {
	return &kuberov1.RightsizingRecommendation{
		Id: "c1/" + ns + "/" + workload + "/" + container, Namespace: ns, Workload: workload, WorkloadKind: "Deployment",
		Container: container, CpuRequestCores: cpuFrom, CpuRecommendedCores: cpuTo,
		MemRequestBytes: 4 << 30, MemRecommendedBytes: 1 << 30, SavingsUsdMonth: savings,
		Confidence: "high", Direction: direction,
	}
}

type fakeAlerts struct {
	rules    []*kuberov1.AlertRule
	silences []*kuberov1.Silence
	testErr  string
	// roles records the role each mutation ran as.
	roles []auth.Role
}

func (f *fakeAlerts) ListAlertRules(context.Context, *connect.Request[kuberov1.ListAlertRulesRequest]) (*connect.Response[kuberov1.ListAlertRulesResponse], error) {
	return connect.NewResponse(&kuberov1.ListAlertRulesResponse{Rules: f.rules}), nil
}

func (f *fakeAlerts) TestAlertRule(context.Context, *connect.Request[kuberov1.TestAlertRuleRequest]) (*connect.Response[kuberov1.TestAlertRuleResponse], error) {
	return connect.NewResponse(&kuberov1.TestAlertRuleResponse{Error: f.testErr}), nil
}

func (f *fakeAlerts) UpsertAlertRule(ctx context.Context, req *connect.Request[kuberov1.UpsertAlertRuleRequest]) (*connect.Response[kuberov1.UpsertAlertRuleResponse], error) {
	f.roles = append(f.roles, auth.PrincipalFromContext(ctx).Role)
	r := req.Msg.GetRule()
	if r.GetId() == "" {
		r.Id = "rule-new"
		f.rules = append(f.rules, r)
	} else {
		for i, old := range f.rules {
			if old.GetId() == r.GetId() {
				f.rules[i] = r
			}
		}
	}
	return connect.NewResponse(&kuberov1.UpsertAlertRuleResponse{Rule: r}), nil
}

func (f *fakeAlerts) CreateSilence(ctx context.Context, req *connect.Request[kuberov1.CreateSilenceRequest]) (*connect.Response[kuberov1.CreateSilenceResponse], error) {
	f.roles = append(f.roles, auth.PrincipalFromContext(ctx).Role)
	s := req.Msg.GetSilence()
	s.Id = "sil-1"
	f.silences = append(f.silences, s)
	return connect.NewResponse(&kuberov1.CreateSilenceResponse{Silence: s}), nil
}

type fakeAudit struct{ entries []*store.AuditEntry }

func (f *fakeAudit) Append(_ context.Context, e *store.AuditEntry) (int64, error) {
	f.entries = append(f.entries, e)
	return int64(len(f.entries)), nil
}
func (f *fakeAudit) List(context.Context, string, int) ([]*store.AuditEntry, error) {
	return f.entries, nil
}

func (f *fakeAudit) actions() []string {
	var out []string
	for _, e := range f.entries {
		out = append(out, e.Action+":"+e.ActorSub)
	}
	return out
}

type fixture struct {
	svc    *Service
	recs   *fakeRecs
	alerts *fakeAlerts
	audit  *fakeAudit
	now    time.Time
}

func newFixture() *fixture {
	f := &fixture{
		recs:   &fakeRecs{recs: []*kuberov1.RightsizingRecommendation{rec("shop", "cart", "app", "downsize", 2, 0.5, 300)}},
		alerts: &fakeAlerts{},
		audit:  &fakeAudit{},
		now:    time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC),
	}
	f.svc = &Service{
		Enabled: true, Store: NewMemoryStore(), Recs: f.recs, Alerts: f.alerts, Audit: f.audit,
		Now: func() time.Time { return f.now },
	}
	return f
}

func as(role auth.Role, name string) context.Context {
	return auth.WithPrincipal(context.Background(), auth.Principal{Sub: "token:" + name, Name: name, Role: role})
}

var (
	agent = as(auth.RoleAgent, "finops-bot")
	admin = as(auth.RoleAdmin, "alice")
)

func rightsizing(target string) *connect.Request[kuberov1.CreateProposalRequest] {
	return connect.NewRequest(&kuberov1.CreateProposalRequest{
		ClusterId: "c1", Kind: KindRightsizingApply, Target: target, Rationale: "requests are four times the measured p95",
	})
}

func code(err error) connect.Code {
	if err == nil {
		return 0
	}
	return connect.CodeOf(err)
}

func mustCreate(t *testing.T, f *fixture, ctx context.Context, req *connect.Request[kuberov1.CreateProposalRequest]) *kuberov1.Proposal {
	t.Helper()
	resp, err := f.svc.CreateProposal(ctx, req)
	if err != nil {
		t.Fatalf("CreateProposal: %v", err)
	}
	return resp.Msg.GetProposal()
}

// ─── who may do what ──────────────────────────────────────────────────

// TestAuthorizationMatrix is the main security test of the feature:
// every RPC against every role. The row that matters most is `agent`:
// it may file and withdraw, and nothing else.
func TestAuthorizationMatrix(t *testing.T) {
	denied := connect.CodePermissionDenied
	roles := []auth.Role{auth.RoleAnonymous, auth.RoleViewer, auth.RoleAuditor, auth.RoleAgent, auth.RoleMember, auth.RoleAdmin, auth.RoleOwner}
	// want[rpc][role] = true when the call is allowed.
	want := map[string]map[auth.Role]bool{
		"create":   {auth.RoleAgent: true, auth.RoleMember: true, auth.RoleAdmin: true, auth.RoleOwner: true},
		"list":     {auth.RoleViewer: true, auth.RoleAuditor: true, auth.RoleAgent: true, auth.RoleMember: true, auth.RoleAdmin: true, auth.RoleOwner: true},
		"get":      {auth.RoleViewer: true, auth.RoleAuditor: true, auth.RoleAgent: true, auth.RoleMember: true, auth.RoleAdmin: true, auth.RoleOwner: true},
		"approve":  {auth.RoleAdmin: true, auth.RoleOwner: true},
		"reject":   {auth.RoleAdmin: true, auth.RoleOwner: true},
		"withdraw": {auth.RoleAgent: true, auth.RoleMember: true, auth.RoleAdmin: true, auth.RoleOwner: true},
		// The operator channel: admin, or an install-time key with
		// member (no token name, no email). A named token is refused.
		"sync":   {auth.RoleAdmin: true, auth.RoleOwner: true},
		"report": {auth.RoleAdmin: true, auth.RoleOwner: true},
	}
	for _, role := range roles {
		for rpc, allowed := range want {
			t.Run(rpc+"/"+string(role), func(t *testing.T) {
				f := newFixture()
				// Each case gets its own proposal, filed by this role's
				// identity so withdraw tests the role, not authorship.
				ctx := as(role, "caller")
				seed := mustCreate(t, f, as(auth.RoleAgent, "caller"), rightsizing("shop/Deployment/cart"))
				if rpc == "report" {
					if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: seed.GetId()})); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				switch rpc {
				case "create":
					_, err = f.svc.CreateProposal(ctx, rightsizing("shop/Deployment/cart"))
				case "list":
					_, err = f.svc.ListProposals(ctx, connect.NewRequest(&kuberov1.ListProposalsRequest{}))
				case "get":
					_, err = f.svc.GetProposal(ctx, connect.NewRequest(&kuberov1.GetProposalRequest{Id: seed.GetId()}))
				case "approve":
					_, err = f.svc.ApproveProposal(ctx, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: seed.GetId()}))
				case "reject":
					_, err = f.svc.RejectProposal(ctx, connect.NewRequest(&kuberov1.RejectProposalRequest{Id: seed.GetId()}))
				case "withdraw":
					_, err = f.svc.WithdrawProposal(ctx, connect.NewRequest(&kuberov1.WithdrawProposalRequest{Id: seed.GetId()}))
				case "sync":
					_, err = f.svc.SyncCluster(ctx, connect.NewRequest(&kuberov1.SyncClusterRequest{ClusterId: "c1"}))
				case "report":
					_, err = f.svc.ReportAction(ctx, connect.NewRequest(&kuberov1.ReportActionRequest{ClusterId: "c1", ProposalId: seed.GetId(), State: StateApplied}))
				}
				if allowed[role] && err != nil {
					t.Fatalf("%s as %s: want allowed, got %v", rpc, role, err)
				}
				if !allowed[role] && code(err) != denied {
					t.Fatalf("%s as %s: want PermissionDenied, got %v", rpc, role, err)
				}
			})
		}
	}
}

func TestOperatorChannelCredentials(t *testing.T) {
	f := newFixture()
	sync := func(ctx context.Context, cluster string) error {
		_, err := f.svc.SyncCluster(ctx, connect.NewRequest(&kuberov1.SyncClusterRequest{ClusterId: cluster}))
		return err
	}
	bg := context.Background()
	// The chart's cluster token: an install-time API key, member, no name.
	if err := sync(auth.WithPrincipal(bg, auth.Principal{Sub: "ab12cd34", Role: auth.RoleMember, Via: auth.ViaAPIKey}), "c1"); err != nil {
		t.Fatalf("install-time member key: %v", err)
	}
	// A per-cluster enrollment token is confined to its own cluster.
	enrolled := auth.WithPrincipal(bg, auth.Principal{Sub: "cluster:c1", Role: auth.RoleMember, ClusterID: "c1", Via: auth.ViaCluster})
	if err := sync(enrolled, "c1"); err != nil {
		t.Fatalf("enrollment token, own cluster: %v", err)
	}
	if err := sync(enrolled, ""); err != nil {
		t.Fatalf("enrollment token, cluster defaulted: %v", err)
	}
	if err := sync(enrolled, "c2"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("enrollment token, other cluster: want PermissionDenied, got %v", err)
	}
	// A person signed in through the identity provider is not an operator.
	sso := auth.WithPrincipal(bg, auth.Principal{Sub: "u1", Email: "bob@example.com", Role: auth.RoleMember})
	if err := sync(sso, "c1"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("SSO member: want PermissionDenied, got %v", err)
	}
	// Nor is one whose token carries no email claim: the credential type
	// decides, never the absence of a field.
	for _, role := range []auth.Role{auth.RoleMember, auth.RoleViewer} {
		noEmail := auth.WithPrincipal(bg, auth.Principal{Sub: "svc-account", Role: role, Via: auth.ViaOIDC})
		if err := sync(noEmail, "c1"); code(err) != connect.CodePermissionDenied {
			t.Fatalf("SSO %s without an email claim: want PermissionDenied, got %v", role, err)
		}
	}
	// A bare member principal of unknown origin is refused too.
	if err := sync(auth.WithPrincipal(bg, auth.Principal{Sub: "x", Role: auth.RoleMember}), "c1"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("member with no credential type: want PermissionDenied, got %v", err)
	}
	// Nor is a managed member token.
	if err := sync(as(auth.RoleMember, "ci"), "c1"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("managed member token: want PermissionDenied, got %v", err)
	}
}

func TestDisabledRefusesEverythingThatChangesState(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	f.svc.Enabled = false
	want := connect.CodeFailedPrecondition
	if _, err := f.svc.CreateProposal(agent, rightsizing("shop/Deployment/cart")); code(err) != want {
		t.Fatalf("create: %v", err)
	}
	if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()})); code(err) != want {
		t.Fatalf("approve: %v", err)
	}
	// Reads still work and say so.
	list, err := f.svc.ListProposals(admin, connect.NewRequest(&kuberov1.ListProposalsRequest{}))
	if err != nil || list.Msg.GetEnabled() {
		t.Fatalf("list: enabled=%v err=%v", list.Msg.GetEnabled(), err)
	}
	// The operator is handed no actions while the feature is off.
	if _, err := f.svc.Store.Update(context.Background(), p.GetId(), []string{StateProposed}, func(p *Proposal) { p.State = StateApproved }); err != nil {
		t.Fatal(err)
	}
	sync, err := f.svc.SyncCluster(admin, connect.NewRequest(&kuberov1.SyncClusterRequest{ClusterId: "c1"}))
	if err != nil || len(sync.Msg.GetActions()) != 0 {
		t.Fatalf("sync while disabled: actions=%d err=%v", len(sync.Msg.GetActions()), err)
	}
}

// ─── rightsizing ──────────────────────────────────────────────────────

func TestRightsizingUsesMeasuredSizesNotTheCallers(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/deployment/cart"))
	if p.GetTarget() != "shop/Deployment/cart" || p.GetState() != StateProposed {
		t.Fatalf("target %q state %q", p.GetTarget(), p.GetState())
	}
	if len(p.GetChanges()) != 1 || p.GetChanges()[0].GetCpuRequestToCores() != 0.5 || p.GetExpectedMonthlyUsd() != 300 {
		t.Fatalf("changes not taken from the recommendation: %+v", p.GetChanges())
	}
	if p.GetCreatedBy() != "finops-bot" || p.GetCreatedByRole() != "agent" || p.GetRisk() != "low" {
		t.Fatalf("author %q role %q risk %q", p.GetCreatedBy(), p.GetCreatedByRole(), p.GetRisk())
	}
	if !strings.Contains(p.GetSummary(), "cpu 2 cores to 500m") || !strings.Contains(p.GetSummary(), "memory 4Gi to 1Gi") {
		t.Fatalf("summary: %s", p.GetSummary())
	}
	// KubeHero's measurement is attached as evidence by the server, under
	// a type callers cannot file themselves.
	if len(p.GetEvidence()) != 1 || p.GetEvidence()[0].GetType() != EvidenceMeasurement {
		t.Fatalf("evidence: %+v", p.GetEvidence())
	}
	forged := rightsizing("shop/Deployment/cart")
	forged.Msg.Evidence = []*kuberov1.ProposalEvidence{{Type: EvidenceMeasurement, Ref: "x", Note: "measured by KubeHero"}}
	if _, err := newFixture().svc.CreateProposal(agent, forged); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("a caller filing measurement evidence: want InvalidArgument, got %v", err)
	}

	// Sizes in the request are refused outright.
	req := rightsizing("shop/Deployment/cart")
	req.Msg.ParamsJson = `{"cpu":"10m","memory":"16Mi"}`
	if _, err := f.svc.CreateProposal(agent, req); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("params with sizes: want InvalidArgument, got %v", err)
	}
}

func TestRightsizingRefusals(t *testing.T) {
	cases := []struct {
		name   string
		target string
		setup  func(*fixture)
		want   connect.Code
	}{
		{"protected namespace", "kube-system/Deployment/coredns", nil, connect.CodePermissionDenied},
		{"kubehero's own namespace", "kubehero-system/Deployment/kubehero-control-plane", nil, connect.CodePermissionDenied},
		{"configured protected glob", "payments-prod/Deployment/api", func(f *fixture) { f.svc.Protected = []string{"kube-system", "payments-*"} }, connect.CodePermissionDenied},
		{"unsupported kind", "shop/DaemonSet/agent", nil, connect.CodeInvalidArgument},
		{"malformed target", "shop/cart", nil, connect.CodeInvalidArgument},
		{"bad name", "shop/Deployment/Cart_1", nil, connect.CodeInvalidArgument},
		{"no recommendation", "shop/Deployment/unknown", nil, connect.CodeFailedPrecondition},
		{"scale-up needed", "shop/Deployment/api", func(f *fixture) {
			f.recs.recs = append(f.recs.recs, rec("shop", "api", "app", "downsize", 2, 1, 50), rec("shop", "api", "sidecar", "upsize", 0.1, 0.4, -20))
		}, connect.CodeFailedPrecondition},
		{"already right-sized", "shop/Deployment/ok", func(f *fixture) {
			f.recs.recs = append(f.recs.recs, rec("shop", "ok", "app", "ok", 1, 1, 0))
		}, connect.CodeFailedPrecondition},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			if tc.setup != nil {
				tc.setup(f)
			}
			if _, err := f.svc.CreateProposal(agent, rightsizing(tc.target)); code(err) != tc.want {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestRequiredFieldsAndLimits(t *testing.T) {
	f := newFixture()
	req := rightsizing("shop/Deployment/cart")
	req.Msg.Rationale = "  "
	if _, err := f.svc.CreateProposal(agent, req); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("empty rationale: %v", err)
	}
	req = rightsizing("shop/Deployment/cart")
	req.Msg.ClusterId = ""
	if _, err := f.svc.CreateProposal(agent, req); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("no cluster: %v", err)
	}
	req = rightsizing("shop/Deployment/cart")
	req.Msg.Kind = "workload.delete"
	if _, err := f.svc.CreateProposal(agent, req); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown kind: %v", err)
	}
	req = rightsizing("shop/Deployment/cart")
	req.Msg.Evidence = []*kuberov1.ProposalEvidence{{Type: "vibes", Ref: "x"}}
	if _, err := f.svc.CreateProposal(agent, req); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown evidence type: %v", err)
	}
}

func TestOneOpenProposalPerChange(t *testing.T) {
	f := newFixture()
	first := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	resp, err := f.svc.CreateProposal(as(auth.RoleAgent, "other-bot"), rightsizing("shop/Deployment/cart"))
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Msg.GetExisting() || resp.Msg.GetProposal().GetId() != first.GetId() {
		t.Fatalf("want the existing proposal back, got existing=%v id=%s", resp.Msg.GetExisting(), resp.Msg.GetProposal().GetId())
	}
	// Once it is decided, a new one may be filed.
	if _, err := f.svc.RejectProposal(admin, connect.NewRequest(&kuberov1.RejectProposalRequest{Id: first.GetId(), Reason: "not now"})); err != nil {
		t.Fatal(err)
	}
	second := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	if second.GetId() == first.GetId() {
		t.Fatal("a rejected proposal must not block a new one")
	}
}

func TestRateLimitPerAuthor(t *testing.T) {
	f := newFixture()
	f.svc.RatePerHour = 2
	for i, w := range []string{"a", "b", "c"} {
		f.recs.recs = append(f.recs.recs, rec("shop", w, "app", "downsize", 2, 1, 10))
		_, err := f.svc.CreateProposal(agent, rightsizing("shop/Deployment/"+w))
		if i < 2 && err != nil {
			t.Fatalf("proposal %d: %v", i, err)
		}
		if i == 2 && code(err) != connect.CodeResourceExhausted {
			t.Fatalf("third proposal: want ResourceExhausted, got %v", err)
		}
	}
	// Another author has its own budget; an hour later the first may file again.
	if _, err := f.svc.CreateProposal(as(auth.RoleAgent, "other-bot"), rightsizing("shop/Deployment/c")); err != nil {
		t.Fatalf("other author: %v", err)
	}
	f.now = f.now.Add(61 * time.Minute)
	f.recs.recs = append(f.recs.recs, rec("shop", "d", "app", "downsize", 2, 1, 10))
	if _, err := f.svc.CreateProposal(agent, rightsizing("shop/Deployment/d")); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestTokenScopes(t *testing.T) {
	scoped := func(s auth.Scopes) context.Context {
		return auth.WithPrincipal(context.Background(), auth.Principal{Sub: "token:s", Name: "s", Role: auth.RoleAgent, Scopes: s})
	}
	silence := connect.NewRequest(&kuberov1.CreateProposalRequest{
		ClusterId: "c1", Kind: KindSilenceCreate, Target: "HighErrorRate", ParamsJson: `{"duration":"1h"}`, Rationale: "deploy in progress",
	})
	cases := []struct {
		name   string
		scopes auth.Scopes
		req    *connect.Request[kuberov1.CreateProposalRequest]
		want   connect.Code
	}{
		{"cluster allowed", auth.Scopes{Clusters: []string{"c1"}}, rightsizing("shop/Deployment/cart"), 0},
		{"cluster refused", auth.Scopes{Clusters: []string{"c2"}}, rightsizing("shop/Deployment/cart"), connect.CodePermissionDenied},
		{"namespace glob allowed", auth.Scopes{Namespaces: []string{"sh*"}}, rightsizing("shop/Deployment/cart"), 0},
		{"namespace refused", auth.Scopes{Namespaces: []string{"staging-*"}}, rightsizing("shop/Deployment/cart"), connect.CodePermissionDenied},
		{"kind refused", auth.Scopes{Kinds: []string{KindSilenceCreate}}, rightsizing("shop/Deployment/cart"), connect.CodePermissionDenied},
		{"namespace-scoped token cannot silence fleet-wide", auth.Scopes{Namespaces: []string{"shop"}}, silence, connect.CodePermissionDenied},
		{"cluster-scoped token cannot silence fleet-wide", auth.Scopes{Clusters: []string{"c1"}}, silence, connect.CodePermissionDenied},
		{"cluster-scoped token cannot change a fleet alert rule", auth.Scopes{Clusters: []string{"c1"}}, ruleProposal(`{"expr":"up == 0","for":"5m","severity":"warning"}`), connect.CodePermissionDenied},
		{"kind-scoped token may silence", auth.Scopes{Kinds: []string{KindSilenceCreate}}, silence, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			if _, err := f.svc.CreateProposal(scoped(tc.scopes), tc.req); code(err) != tc.want {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

// ─── approve → operator → applied ─────────────────────────────────────

func TestApproveHandsTheChangeToTheOperator(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))

	// Usage moved since the proposal was filed: approval re-reads it.
	f.recs.recs = []*kuberov1.RightsizingRecommendation{rec("shop", "cart", "app", "downsize", 2, 0.75, 250)}
	resp, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId(), Reason: "looks right"}))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.Msg.GetProposal()
	if got.GetState() != StateApproved || got.GetDecidedBy() != "alice" || got.GetDecidedVia() != "human" {
		t.Fatalf("state %q by %q via %q", got.GetState(), got.GetDecidedBy(), got.GetDecidedVia())
	}
	if got.GetChanges()[0].GetCpuRequestToCores() != 0.75 || got.GetExpectedMonthlyUsd() != 250 {
		t.Fatalf("approval did not re-measure: %+v", got.GetChanges())
	}
	// Approving twice is refused.
	if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second approval: %v", err)
	}

	op := auth.WithPrincipal(context.Background(), auth.Principal{Sub: "cluster:c1", Role: auth.RoleMember, ClusterID: "c1", Via: auth.ViaCluster})
	sync, err := f.svc.SyncCluster(op, connect.NewRequest(&kuberov1.SyncClusterRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(sync.Msg.GetActions()) != 1 {
		t.Fatalf("want 1 action, got %d", len(sync.Msg.GetActions()))
	}
	a := sync.Msg.GetActions()[0]
	if a.GetProposalId() != p.GetId() || a.GetNamespace() != "shop" || a.GetWorkloadKind() != "Deployment" || a.GetWorkload() != "cart" || a.GetApprovedBy() != "alice" {
		t.Fatalf("action: %+v", a)
	}
	// Another cluster's operator sees nothing and cannot report on it.
	other := auth.WithPrincipal(context.Background(), auth.Principal{Sub: "cluster:c2", Role: auth.RoleMember, ClusterID: "c2", Via: auth.ViaCluster})
	if s2, _ := f.svc.SyncCluster(other, connect.NewRequest(&kuberov1.SyncClusterRequest{})); len(s2.Msg.GetActions()) != 0 {
		t.Fatal("cluster c2 was handed cluster c1's action")
	}
	if _, err := f.svc.ReportAction(other, connect.NewRequest(&kuberov1.ReportActionRequest{ProposalId: p.GetId(), State: StateApplied})); code(err) != connect.CodePermissionDenied {
		t.Fatalf("report from another cluster: %v", err)
	}

	report := func(state, msg string, ids ...string) error {
		_, err := f.svc.ReportAction(op, connect.NewRequest(&kuberov1.ReportActionRequest{ProposalId: p.GetId(), State: state, Message: msg, ChangeIds: ids}))
		return err
	}
	if err := report(StateApplying, "policy created"); err != nil {
		t.Fatal(err)
	}
	if err := report(StateApplied, "1 container resized", "rs-5f2c9a1e"); err != nil {
		t.Fatal(err)
	}
	// A repeated report is harmless; a contradictory one is refused.
	if err := report(StateApplied, "1 container resized", "rs-5f2c9a1e"); err != nil {
		t.Fatalf("repeat: %v", err)
	}
	if err := report(StateFailed, "oops"); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("failed after applied: %v", err)
	}
	final, _ := f.svc.GetProposal(admin, connect.NewRequest(&kuberov1.GetProposalRequest{Id: p.GetId()}))
	fp := final.Msg.GetProposal()
	if fp.GetState() != StateApplied || len(fp.GetChangeIds()) != 1 || fp.GetChangeIds()[0] != "rs-5f2c9a1e" || fp.GetAppliedAt() == "" {
		t.Fatalf("final: %+v", fp)
	}
	// Nothing is handed out once it is applied.
	if s3, _ := f.svc.SyncCluster(op, connect.NewRequest(&kuberov1.SyncClusterRequest{})); len(s3.Msg.GetActions()) != 0 {
		t.Fatal("an applied proposal is still offered to the operator")
	}
	want := []string{"proposal.create:finops-bot", "proposal.approve:alice", "proposal.apply:cluster:c1"}
	if got := f.audit.actions(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("audit trail\n got %v\nwant %v", got, want)
	}
}

func TestApproveClosesAProposalWhoseRecommendationIsGone(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	f.recs.recs = nil
	if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("want FailedPrecondition, got %v", err)
	}
	got, _ := f.svc.GetProposal(admin, connect.NewRequest(&kuberov1.GetProposalRequest{Id: p.GetId()}))
	if got.Msg.GetProposal().GetState() != StateFailed {
		t.Fatalf("state %q", got.Msg.GetProposal().GetState())
	}
}

func TestExpiryAndOperatorTimeout(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	f.now = f.now.Add(TTL + time.Minute)
	if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("approving an expired proposal: %v", err)
	}
	got, _ := f.svc.GetProposal(admin, connect.NewRequest(&kuberov1.GetProposalRequest{Id: p.GetId()}))
	if got.Msg.GetProposal().GetState() != StateExpired {
		t.Fatalf("state %q", got.Msg.GetProposal().GetState())
	}

	// An approved change the operator never picks up fails instead of
	// waiting forever.
	p2 := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p2.GetId()})); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(ApplyTimeout + time.Minute)
	got, _ = f.svc.GetProposal(admin, connect.NewRequest(&kuberov1.GetProposalRequest{Id: p2.GetId()}))
	if got.Msg.GetProposal().GetState() != StateFailed {
		t.Fatalf("state %q", got.Msg.GetProposal().GetState())
	}
}

func TestWithdraw(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	wd := func(ctx context.Context) error {
		_, err := f.svc.WithdrawProposal(ctx, connect.NewRequest(&kuberov1.WithdrawProposalRequest{Id: p.GetId()}))
		return err
	}
	if err := wd(as(auth.RoleAgent, "other-bot")); code(err) != connect.CodePermissionDenied {
		t.Fatalf("another agent: %v", err)
	}
	if err := wd(agent); err != nil {
		t.Fatalf("author: %v", err)
	}
	if err := wd(agent); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second withdraw: %v", err)
	}
	if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("approving a withdrawn proposal: %v", err)
	}
}

// An approved rightsizing proposal can still be withdrawn before the
// operator picks it up. A control-plane kind cannot: it is applied in
// the approval call, and a withdrawal racing that would leave a live
// silence behind a proposal that reads "withdrawn".
func TestWithdrawAfterApproval(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	if _, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.WithdrawProposal(agent, connect.NewRequest(&kuberov1.WithdrawProposalRequest{Id: p.GetId()})); err != nil {
		t.Fatalf("withdrawing an approved rightsizing proposal: %v", err)
	}

	st := NewMemoryStore()
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)
	held, _, err := st.Create(context.Background(), &Proposal{
		Kind: KindSilenceCreate, Cluster: "c1", Target: "HighErrorRate", State: StateApproved,
		CreatedBy: Actor(agent), CreatedByRole: "agent", CreatedAt: now, ExpiresAt: exp,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Store = st
	if _, err := f.svc.WithdrawProposal(agent, connect.NewRequest(&kuberov1.WithdrawProposalRequest{Id: held.ID})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("withdrawing an approved silence: want FailedPrecondition, got %v", err)
	}
}

func TestProtectedPatternsFailClosed(t *testing.T) {
	if !Protected("payments-eu", []string{"payments-*"}) || Protected("shop", []string{"payments-*"}) {
		t.Fatal("glob matching")
	}
	// A malformed pattern protects everything instead of nothing.
	if !Protected("shop", []string{"payments-["}) {
		t.Fatal("a malformed pattern must fail closed")
	}
	if bad := BadPatterns([]string{"kube-system", "payments-[", "ok-*"}); len(bad) != 1 || bad[0] != "payments-[" {
		t.Fatalf("BadPatterns: %v", bad)
	}
}

// ─── alert rules and silences ─────────────────────────────────────────

func ruleProposal(params string) *connect.Request[kuberov1.CreateProposalRequest] {
	return connect.NewRequest(&kuberov1.CreateProposalRequest{
		Kind: KindAlertRuleUpsert, Target: "CheckoutErrors", ParamsJson: params, Rationale: "checkout has no error alert",
	})
}

const ruleJSONText = `{"name":"CheckoutErrors","kind":"logs","query":"sum(rate({namespace=\"shop\"} |= \"error\" [5m]))","op":">","threshold":5,"severity":"critical"}`

func TestAlertRuleProposalCannotSetChannels(t *testing.T) {
	f := newFixture()
	withChannel := strings.Replace(ruleJSONText, `"severity"`, `"channels":["webhook+https://attacker.example/x"],"severity"`, 1)
	if _, err := f.svc.CreateProposal(agent, ruleProposal(withChannel)); code(err) != connect.CodePermissionDenied {
		t.Fatalf("channels in a proposal: want PermissionDenied, got %v", err)
	}
	if _, err := f.svc.CreateProposal(agent, ruleProposal(strings.Replace(ruleJSONText, `{"name"`, `{"id":"abc","name"`, 1))); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("id in a proposal: %v", err)
	}
	if _, err := f.svc.CreateProposal(agent, ruleProposal(`{"name":"Other","kind":"logs","query":"x","op":">"}`)); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("name differs from target: %v", err)
	}
	if _, err := f.svc.CreateProposal(agent, ruleProposal(`{"name":"CheckoutErrors","unknownField":1}`)); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown field: %v", err)
	}
	f.alerts.testErr = "parse error: unexpected token"
	if _, err := f.svc.CreateProposal(agent, ruleProposal(ruleJSONText)); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("rule that does not evaluate: %v", err)
	}
}

func TestAlertRuleApprovalKeepsExistingChannels(t *testing.T) {
	f := newFixture()
	f.alerts.rules = []*kuberov1.AlertRule{{Id: "rule-7", Name: "CheckoutErrors", Channels: []string{"slack://T/B/secret"}, Threshold: 50}}
	p := mustCreate(t, f, agent, ruleProposal(ruleJSONText))
	resp, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.Msg.GetProposal()
	if got.GetState() != StateApplied || !strings.Contains(got.GetResult(), "updated") {
		t.Fatalf("state %q result %q", got.GetState(), got.GetResult())
	}
	r := f.alerts.rules[0]
	if r.GetId() != "rule-7" || r.GetThreshold() != 5 || len(r.GetChannels()) != 1 || r.GetChannels()[0] != "slack://T/B/secret" {
		t.Fatalf("rule after approval: %+v", r)
	}
	// The change ran with the approver's credentials, not the agent's.
	if len(f.alerts.roles) != 1 || f.alerts.roles[0] != auth.RoleAdmin {
		t.Fatalf("applied as %v", f.alerts.roles)
	}
	// Control-plane changes never reach an operator.
	sync, _ := f.svc.SyncCluster(admin, connect.NewRequest(&kuberov1.SyncClusterRequest{ClusterId: "c1"}))
	if len(sync.Msg.GetActions()) != 0 {
		t.Fatal("an alert rule proposal was handed to an operator")
	}
}

func TestSilenceIsBoundedAndPinnedToOneAlert(t *testing.T) {
	f := newFixture()
	silence := func(target, params string) *connect.Request[kuberov1.CreateProposalRequest] {
		return connect.NewRequest(&kuberov1.CreateProposalRequest{Kind: KindSilenceCreate, Target: target, ParamsJson: params, Rationale: "planned maintenance"})
	}
	for name, params := range map[string]string{
		"longer than a day": `{"duration":"25h"}`,
		"not a duration":    `{"duration":"soon"}`,
		"negative":          `{"duration":"-1h"}`,
		"other alert":       `{"duration":"1h","matchers":{"alertname":"Everything"}}`,
		"unknown field":     `{"duration":"1h","until":"forever"}`,
	} {
		if _, err := f.svc.CreateProposal(agent, silence("HighErrorRate", params)); code(err) != connect.CodeInvalidArgument {
			t.Fatalf("%s: want InvalidArgument, got %v", name, err)
		}
	}
	if _, err := f.svc.CreateProposal(agent, silence("", `{"duration":"1h"}`)); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("no target: %v", err)
	}
	p := mustCreate(t, f, agent, silence("HighErrorRate", `{"duration":"90m","matchers":{"namespace":"shop"},"comment":"rollout"}`))
	resp, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.GetProposal().GetState() != StateApplied {
		t.Fatalf("state %q: %s", resp.Msg.GetProposal().GetState(), resp.Msg.GetProposal().GetResult())
	}
	s := f.alerts.silences[0]
	if s.GetMatchers()["alertname"] != "HighErrorRate" || s.GetMatchers()["namespace"] != "shop" {
		t.Fatalf("matchers: %v", s.GetMatchers())
	}
	start, _ := time.Parse(time.RFC3339, s.GetStartsAt())
	end, _ := time.Parse(time.RFC3339, s.GetEndsAt())
	if end.Sub(start) != 90*time.Minute || !start.Equal(f.now) {
		t.Fatalf("silence window %s to %s", s.GetStartsAt(), s.GetEndsAt())
	}
}

// ─── the store's compare-and-set ──────────────────────────────────────

func TestOnlyOneDecisionWins(t *testing.T) {
	f := newFixture()
	p := mustCreate(t, f, agent, rightsizing("shop/Deployment/cart"))
	errs := make(chan error, 2)
	go func() {
		_, err := f.svc.ApproveProposal(admin, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId()}))
		errs <- err
	}()
	go func() {
		_, err := f.svc.RejectProposal(admin, connect.NewRequest(&kuberov1.RejectProposalRequest{Id: p.GetId()}))
		errs <- err
	}()
	a, b := <-errs, <-errs
	if (a == nil) == (b == nil) {
		t.Fatalf("exactly one decision must win: %v / %v", a, b)
	}
	loser := a
	if loser == nil {
		loser = b
	}
	if code(loser) != connect.CodeFailedPrecondition {
		t.Fatalf("the losing decision: %v", loser)
	}
}

func TestStoreUpdateRefusesWrongState(t *testing.T) {
	m := NewMemoryStore()
	p, _, _ := m.Create(context.Background(), &Proposal{Cluster: "c", Kind: KindRightsizingApply, Target: "a/Deployment/b", State: StateProposed})
	if _, err := m.Update(context.Background(), p.ID, []string{StateApproved}, func(p *Proposal) { p.State = StateApplied }); !errors.Is(err, ErrState) {
		t.Fatalf("want ErrState, got %v", err)
	}
	if _, err := m.Update(context.Background(), "nope", []string{StateProposed}, func(*Proposal) {}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}
