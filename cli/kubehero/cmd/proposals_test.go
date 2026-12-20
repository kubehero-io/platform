// SPDX-License-Identifier: Apache-2.0
// Copyright (c) KubeHero contributors

package cmd

import (
	"context"
	"sort"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kubehero-io/platform/cli/kubehero/internal/config"
	"github.com/kubehero-io/platform/cli/kubehero/internal/mcpserver"
	"github.com/kubehero-io/platform/cli/kubehero/internal/rpc"
	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
)

const fakeProposalID = "7c1f0a52-3b1e-4d0c-9a51-0d6f1b2c3d4e"

func fakeProposal(state string) *kuberov1.Proposal {
	return &kuberov1.Proposal{
		Id: fakeProposalID, ClusterId: "prod-eu", Kind: "rightsizing.apply", Target: "shop/Deployment/cart",
		ParamsJson: "{}", Rationale: "requests are 4x the measured p95", ExpectedMonthlyUsd: 310, Risk: "low", State: state,
		CreatedBy: "finops-bot", CreatedByRole: "agent", CreatedAt: "2026-09-28T11:00:00Z", ExpiresAt: "2026-10-05T11:00:00Z",
		Summary: "shop/Deployment/cart · app: cpu 2 cores to 500m · saves about $310 a month",
		Changes: []*kuberov1.ProposalChange{{Container: "app", CpuRequestFromCores: 2, CpuRequestToCores: 0.5,
			MemRequestFromBytes: 4 << 30, MemRequestToBytes: 1 << 30, SavingsUsdMonth: 310, Confidence: "high", Direction: "downsize"}},
		Evidence: []*kuberov1.ProposalEvidence{{Type: "recommendation", Ref: "prod-eu/shop/cart/app", Note: "measured by KubeHero"}},
	}
}

func (f *fakeCP) CreateProposal(_ context.Context, req *connect.Request[kuberov1.CreateProposalRequest]) (*connect.Response[kuberov1.CreateProposalResponse], error) {
	record(f, "CreateProposal", req)
	return connect.NewResponse(&kuberov1.CreateProposalResponse{Proposal: fakeProposal("proposed")}), nil
}

func (f *fakeCP) ListProposals(_ context.Context, req *connect.Request[kuberov1.ListProposalsRequest]) (*connect.Response[kuberov1.ListProposalsResponse], error) {
	record(f, "ListProposals", req)
	return connect.NewResponse(&kuberov1.ListProposalsResponse{Proposals: []*kuberov1.Proposal{fakeProposal("proposed")}, Enabled: true}), nil
}

func (f *fakeCP) GetProposal(_ context.Context, req *connect.Request[kuberov1.GetProposalRequest]) (*connect.Response[kuberov1.GetProposalResponse], error) {
	record(f, "GetProposal", req)
	return connect.NewResponse(&kuberov1.GetProposalResponse{Proposal: fakeProposal("proposed")}), nil
}

func (f *fakeCP) ApproveProposal(_ context.Context, req *connect.Request[kuberov1.ApproveProposalRequest]) (*connect.Response[kuberov1.ApproveProposalResponse], error) {
	record(f, "ApproveProposal", req)
	p := fakeProposal("approved")
	p.DecidedBy, p.DecidedVia = "alice", "human"
	return connect.NewResponse(&kuberov1.ApproveProposalResponse{Proposal: p}), nil
}

func (f *fakeCP) RejectProposal(_ context.Context, req *connect.Request[kuberov1.RejectProposalRequest]) (*connect.Response[kuberov1.RejectProposalResponse], error) {
	record(f, "RejectProposal", req)
	return connect.NewResponse(&kuberov1.RejectProposalResponse{Proposal: fakeProposal("rejected")}), nil
}

func (f *fakeCP) WithdrawProposal(_ context.Context, req *connect.Request[kuberov1.WithdrawProposalRequest]) (*connect.Response[kuberov1.WithdrawProposalResponse], error) {
	record(f, "WithdrawProposal", req)
	return connect.NewResponse(&kuberov1.WithdrawProposalResponse{Proposal: fakeProposal("withdrawn")}), nil
}

func (f *fakeCP) CreateToken(_ context.Context, req *connect.Request[kuberov1.CreateTokenRequest]) (*connect.Response[kuberov1.CreateTokenResponse], error) {
	m := record(f, "CreateToken", req)
	return connect.NewResponse(&kuberov1.CreateTokenResponse{
		Token: &kuberov1.ApiToken{Id: "t1", Name: m.GetName(), Role: m.GetRole(), ExpiresAt: "2026-10-28T12:00:00Z",
			Namespaces: m.GetNamespaces()},
		Secret: "kh_test-secret-shown-once",
	}), nil
}

func (f *fakeCP) ListTokens(_ context.Context, req *connect.Request[kuberov1.ListTokensRequest]) (*connect.Response[kuberov1.ListTokensResponse], error) {
	record(f, "ListTokens", req)
	return connect.NewResponse(&kuberov1.ListTokensResponse{Tokens: []*kuberov1.ApiToken{
		{Id: "t1", Name: "finops-bot", Role: "agent", ExpiresAt: "2099-01-01T00:00:00Z", Namespaces: []string{"shop"}, CreatedBy: "alice"},
		{Id: "t2", Name: "old-bot", Role: "agent", ExpiresAt: "2099-01-01T00:00:00Z", RevokedAt: "2026-09-01T00:00:00Z"},
	}}), nil
}

func (f *fakeCP) RevokeToken(_ context.Context, req *connect.Request[kuberov1.RevokeTokenRequest]) (*connect.Response[kuberov1.RevokeTokenResponse], error) {
	m := record(f, "RevokeToken", req)
	return connect.NewResponse(&kuberov1.RevokeTokenResponse{Token: &kuberov1.ApiToken{Name: m.GetId()}}), nil
}

func TestProposalsCommands(t *testing.T) {
	f := newFakeCP(t, "tok")
	out, _, err := runCLI(t, f, "proposals", "list")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "7c1f0a52", "proposed", "rightsizing.apply shop/Deployment/cart", "$310", "finops-bot (agent)")
	if req := f.got("ListProposals").(*kuberov1.ListProposalsRequest); req.GetState() != "open" {
		t.Errorf("default state = %q", req.GetState())
	}
	if _, _, err := runCLI(t, f, "proposals", "list", "--state", "all", "--mine"); err != nil {
		t.Fatal(err)
	}
	if req := f.got("ListProposals").(*kuberov1.ListProposalsRequest); req.GetState() != "" || req.GetCreatedBy() != "me" {
		t.Errorf("--state all --mine request = %+v", req)
	}

	out, _, err = runCLI(t, f, "proposals", "show", "7c1f")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, fakeProposalID, "requests are 4x the measured p95", "KubeHero's numbers, not the proposer's",
		"cpu 2.00 → 500m", "4.0GiB → 1.0GiB", "[recommendation]")

	// Approve by a unique id prefix; the full id goes to the server.
	out, _, err = runCLI(t, f, "proposals", "approve", "7c1f0a52", "--reason", "matches the review")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "7c1f0a52 approved", "within about 30 seconds")
	if req := f.got("ApproveProposal").(*kuberov1.ApproveProposalRequest); req.GetId() != fakeProposalID || req.GetReason() != "matches the review" {
		t.Errorf("approve request = %+v", req)
	}
	if _, _, err := runCLI(t, f, "proposals", "approve", "ffff"); err == nil || !strings.Contains(err.Error(), "no proposal starts with") {
		t.Errorf("unknown prefix: %v", err)
	}
	if _, _, err := runCLI(t, f, "proposals", "reject", fakeProposalID, "--reason", "freeze"); err != nil {
		t.Fatal(err)
	}
	if req := f.got("RejectProposal").(*kuberov1.RejectProposalRequest); req.GetReason() != "freeze" {
		t.Errorf("reject request = %+v", req)
	}
	if _, _, err := runCLI(t, f, "proposals", "withdraw", "7c1f"); err != nil {
		t.Fatal(err)
	}

	out, _, err = runCLI(t, f, "proposals", "create", "--kind", "rightsizing.apply", "--cluster", "prod-eu",
		"--target", "shop/Deployment/cart", "--rationale", "4x p95", "--evidence", "note=p95 is 300m")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Proposal", "proposed")
	req := f.got("CreateProposal").(*kuberov1.CreateProposalRequest)
	if req.GetClusterId() != "prod-eu" || req.GetTarget() != "shop/Deployment/cart" || len(req.GetEvidence()) != 1 || req.GetEvidence()[0].GetType() != "note" {
		t.Errorf("create request = %+v", req)
	}
	if _, _, err := runCLI(t, f, "proposals", "create", "--kind", "rightsizing.apply"); err == nil {
		t.Error("create without a target and rationale must fail")
	}
}

func TestTokensCommands(t *testing.T) {
	f := newFakeCP(t, "tok")
	out, _, err := runCLI(t, f, "tokens", "create", "finops-bot", "--namespace", "shop", "--expires", "30d")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Token finops-bot (agent)", "kh_test-secret-shown-once", "only time the secret is shown", "namespaces shop", "--allow-proposals")
	if req := f.got("CreateToken").(*kuberov1.CreateTokenRequest); req.GetRole() != "agent" || req.GetExpiresIn() != "30d" || req.GetNamespaces()[0] != "shop" {
		t.Errorf("create request = %+v", req)
	}
	if _, _, err := runCLI(t, f, "tokens", "create", "x", "--role", "owner"); err == nil {
		t.Error("owner tokens cannot be created")
	}
	out, _, err = runCLI(t, f, "tokens", "list")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "finops-bot", "live", "old-bot", "revoked")
	if strings.Contains(out, "kh_") {
		t.Error("list must never print a secret")
	}
	out, _, err = runCLI(t, f, "tokens", "revoke", "finops-bot")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "Revoked finops-bot")
}

func proposalSession(t *testing.T, f *fakeCP) *mcp.ClientSession {
	t.Helper()
	cl, err := rpc.New(&config.Config{Endpoint: f.srv.URL, Token: f.token})
	if err != nil {
		t.Fatal(err)
	}
	server := mcpserver.NewWithOptions(cl, "test", mcpserver.Options{AllowProposals: true})
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "kubehero-test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// The default server must stay exactly the read-only set
// (TestMCPListsReadOnlyTools). With --allow-proposals it gains four
// tools and none of them can decide anything.
func TestMCPProposalToolsAreOptInAndCannotApprove(t *testing.T) {
	f := newFakeCP(t, "tok")
	res, err := proposalSession(t, f).ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		for _, banned := range []string{"approve", "reject", "token", "rule", "arm", "apply", "delete", "exec"} {
			if strings.Contains(tool.Name, banned) {
				t.Errorf("tool %q must not exist: an assistant cannot %s", tool.Name, banned)
			}
		}
		writes := tool.Name == "propose_action" || tool.Name == "withdraw_proposal"
		if tool.Annotations == nil || tool.Annotations.ReadOnlyHint == writes {
			t.Errorf("%s: read-only hint is wrong", tool.Name)
		}
		if writes && (tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint) {
			t.Errorf("%s must be annotated non-destructive", tool.Name)
		}
	}
	sort.Strings(names)
	want := append(append([]string(nil), mcpserver.ToolNames...), mcpserver.ProposalToolNames...)
	sort.Strings(want)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("tools = %v\nwant    %v", names, want)
	}

	// Without the option the proposal tools do not exist at all.
	res, err = mcpSession(t, f).ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if strings.Contains(tool.Name, "propos") {
			t.Errorf("default server exposes %s", tool.Name)
		}
	}
}

func TestMCPProposeAction(t *testing.T) {
	f := newFakeCP(t, "tok")
	cs := proposalSession(t, f)
	ctx := context.Background()
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return textOf(t, res), res.IsError
	}

	text, isErr := call("propose_action", map[string]any{
		"kind": "rightsizing.apply", "cluster_id": "prod-eu", "target": "shop/Deployment/cart",
		"rationale": "requests are 4x the measured p95",
		"evidence":  []map[string]any{{"type": "recommendation", "ref": "prod-eu/shop/cart/app"}},
	})
	if isErr || !strings.Contains(text, fakeProposalID) || !strings.Contains(text, `"state":"proposed"`) {
		t.Fatalf("propose: %s", text)
	}
	req := f.got("CreateProposal").(*kuberov1.CreateProposalRequest)
	if req.GetKind() != "rightsizing.apply" || req.GetParamsJson() != "{}" || req.GetEvidence()[0].GetRef() != "prod-eu/shop/cart/app" {
		t.Errorf("request = %+v", req)
	}
	if f.auths["CreateProposal"] != "Bearer tok" {
		t.Error("proposals must be filed with the configured token")
	}

	// A model cannot smuggle its own sizes into a rightsizing proposal.
	for name, args := range map[string]map[string]any{
		"sizes in params": {"kind": "rightsizing.apply", "cluster_id": "c", "target": "a/Deployment/b", "rationale": "r", "params": map[string]any{"cpu": "10m"}},
		"no cluster":      {"kind": "rightsizing.apply", "target": "a/Deployment/b", "rationale": "r"},
		"no rationale":    {"kind": "rightsizing.apply", "cluster_id": "c", "target": "a/Deployment/b"},
		"unknown kind":    {"kind": "workload.delete", "target": "a/Deployment/b", "rationale": "r"},
		"no target":       {"kind": "silence.create", "rationale": "r"},
	} {
		if text, isErr := call("propose_action", args); !isErr {
			t.Errorf("%s: want a tool error, got %s", name, text)
		}
	}

	text, isErr = call("propose_action", map[string]any{
		"kind": "silence.create", "target": "HighErrorRate", "rationale": "planned rollout",
		"params": map[string]any{"duration": "2h", "comment": "rollout"},
	})
	if isErr {
		t.Fatalf("silence: %s", text)
	}
	if got := f.got("CreateProposal").(*kuberov1.CreateProposalRequest).GetParamsJson(); !strings.Contains(got, `"duration":"2h"`) {
		t.Errorf("params = %s", got)
	}

	if _, isErr = call("list_proposals", map[string]any{"mine": true}); isErr {
		t.Fatal("list_proposals failed")
	}
	if lr := f.got("ListProposals").(*kuberov1.ListProposalsRequest); lr.GetState() != "open" || lr.GetCreatedBy() != "me" || lr.GetLimit() != 20 {
		t.Errorf("list request = %+v", lr)
	}
	if _, isErr = call("list_proposals", map[string]any{"state": "all"}); isErr {
		t.Fatal("list all failed")
	}
	if lr := f.got("ListProposals").(*kuberov1.ListProposalsRequest); lr.GetState() != "" {
		t.Errorf("state all = %q", lr.GetState())
	}
	if _, isErr = call("list_proposals", map[string]any{"state": "exploded"}); !isErr {
		t.Error("bad state must be a tool error")
	}
	if text, isErr = call("get_proposal", map[string]any{"id": fakeProposalID}); isErr || !strings.Contains(text, "cpuRequestToCores") {
		t.Errorf("get_proposal: %s", text)
	}
	if text, isErr = call("withdraw_proposal", map[string]any{"id": fakeProposalID, "reason": "usage went back up"}); isErr || !strings.Contains(text, "withdrawn") {
		t.Errorf("withdraw: %s", text)
	}
	if _, isErr = call("get_proposal", map[string]any{"id": " "}); !isErr {
		t.Error("empty id must be a tool error")
	}
}
