// SPDX-License-Identifier: Apache-2.0
// Copyright (c) KubeHero contributors

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
)

// The proposal tools let an assistant ASK for a change. They are the
// only tools here that write anything, and what they write is a row a
// person has to approve. There is no tool that approves, rejects,
// creates a token or changes a rule: those RPCs also refuse the agent
// role on the server, so this is a convenience boundary on top of an
// enforced one.

type proposeInput struct {
	Kind      string          `json:"kind" jsonschema:"rightsizing.apply (shrink one workload's requests to KubeHero's measured recommendation), alert_rule.upsert (create or change an alert rule) or silence.create (mute one alert for up to 24h)"`
	ClusterID string          `json:"cluster_id,omitempty" jsonschema:"cluster id from list_clusters; required for rightsizing.apply"`
	Target    string          `json:"target" jsonschema:"rightsizing.apply: <namespace>/<Deployment|StatefulSet>/<name>, e.g. shop/Deployment/cart. alert_rule.upsert: the rule name. silence.create: the alert name"`
	Params    map[string]any  `json:"params,omitempty" jsonschema:"rightsizing.apply: leave empty, sizes come from KubeHero. alert_rule.upsert: {name, kind (logs|cost|budget|anomaly|network|event), query, op, threshold, for, severity (info|warn|critical), summary}; channels cannot be set. silence.create: {duration (e.g. 2h, max 24h), matchers (optional label map), comment}"`
	Rationale string          `json:"rationale" jsonschema:"why this change should be made, in plain words; the reviewer reads this first"`
	Evidence  []evidenceInput `json:"evidence,omitempty" jsonschema:"up to 10 pieces of supporting evidence"`
}

type evidenceInput struct {
	Type string `json:"type" jsonschema:"recommendation, alert, logql, anomaly or note"`
	Ref  string `json:"ref,omitempty" jsonschema:"an id, a query or a link the reviewer can follow"`
	Note string `json:"note,omitempty" jsonschema:"what it shows"`
}

type listProposalsInput struct {
	State     string `json:"state,omitempty" jsonschema:"open (default: proposed, approved or applying), proposed, approved, applying, applied, failed, rejected, withdrawn, expired, or all"`
	ClusterID string `json:"cluster_id,omitempty" jsonschema:"limit to one cluster"`
	Kind      string `json:"kind,omitempty" jsonschema:"limit to one proposal kind"`
	Mine      bool   `json:"mine,omitempty" jsonschema:"only proposals filed with this token"`
	Limit     int    `json:"limit,omitempty" jsonschema:"max proposals, 1-50 (default 20)"`
}

type proposalIDInput struct {
	ID     string `json:"id" jsonschema:"proposal id"`
	Reason string `json:"reason,omitempty" jsonschema:"why (withdraw only)"`
}

var proposalKinds = []string{"rightsizing.apply", "alert_rule.upsert", "silence.create"}

func addProposalTools(s *mcp.Server, h *handlers) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: ptr(false)}
	// Filing or withdrawing a proposal changes KubeHero's inbox, not
	// the cluster: not read-only, not destructive.
	writes := &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)}

	mcp.AddTool(s, &mcp.Tool{Name: "propose_action", Title: "Propose a change", Annotations: writes,
		Description: "File a proposal for a person to review. Nothing changes until an admin approves it in KubeHero; then " +
			"KubeHero's operator applies it and it can be undone. Kinds: rightsizing.apply (reduce one workload's CPU / memory " +
			"requests to KubeHero's own measured recommendation; you choose the workload, never the numbers), " +
			"alert_rule.upsert, silence.create. Filing the same open change twice returns the existing proposal."}, h.propose)
	mcp.AddTool(s, &mcp.Tool{Name: "list_proposals", Title: "List proposals", Annotations: readOnly,
		Description: "Proposals and where each one stands: proposed, approved, applying, applied, failed, rejected, withdrawn " +
			"or expired, with who decided and why. Check this before proposing something."}, h.listProposals)
	mcp.AddTool(s, &mcp.Tool{Name: "get_proposal", Title: "Get a proposal", Annotations: readOnly,
		Description: "One proposal in full: the measured change per container, its evidence, the decision and the result, " +
			"including the change ids `kubehero undo` takes."}, h.getProposal)
	mcp.AddTool(s, &mcp.Tool{Name: "withdraw_proposal", Title: "Withdraw a proposal", Annotations: writes,
		Description: "Take back a proposal you filed, before it has been applied. Use it when the evidence no longer holds."}, h.withdrawProposal)
}

// proposalsOff turns the server's "switched off" error into something
// an assistant can relay instead of retrying.
func proposalsOff(err error) error {
	if connect.CodeOf(err) == connect.CodeUnimplemented {
		return errors.New("this KubeHero control plane does not support proposals (it predates agent actions)")
	}
	return err
}

func (h *handlers) propose(ctx context.Context, _ *mcp.CallToolRequest, in proposeInput) (*mcp.CallToolResult, any, error) {
	in.Kind, in.Target, in.ClusterID = strings.TrimSpace(in.Kind), strings.TrimSpace(in.Target), strings.TrimSpace(in.ClusterID)
	if err := oneOf("kind", in.Kind, proposalKinds...); err != nil {
		return nil, nil, err
	}
	if in.Target == "" {
		return nil, nil, errors.New("target is required")
	}
	if err := validText("target", in.Target, 600); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(in.Rationale) == "" {
		return nil, nil, errors.New("rationale is required: say why this change should be made")
	}
	if err := validText("rationale", in.Rationale, 4000); err != nil {
		return nil, nil, err
	}
	if len(in.Evidence) > 10 {
		return nil, nil, errors.New("at most 10 evidence items")
	}
	if in.Kind == "rightsizing.apply" {
		if in.ClusterID == "" {
			return nil, nil, errors.New("cluster_id is required for rightsizing.apply (see list_clusters)")
		}
		if len(in.Params) > 0 {
			return nil, nil, errors.New("rightsizing.apply takes no params: KubeHero applies its own measured recommendation, " +
				"so a proposal names the workload and nothing else")
		}
	}
	params := "{}"
	if len(in.Params) > 0 {
		b, err := json.Marshal(in.Params)
		if err != nil {
			return nil, nil, fmt.Errorf("params: %w", err)
		}
		if len(b) > 16<<10 {
			return nil, nil, errors.New("params are too large")
		}
		params = string(b)
	}
	req := &kuberov1.CreateProposalRequest{
		ClusterId: in.ClusterID, Kind: in.Kind, Target: in.Target, ParamsJson: params, Rationale: strings.TrimSpace(in.Rationale),
	}
	for _, e := range in.Evidence {
		if err := validText("evidence", e.Ref+e.Note, 4000); err != nil {
			return nil, nil, err
		}
		req.Evidence = append(req.Evidence, &kuberov1.ProposalEvidence{Type: strings.TrimSpace(e.Type), Ref: e.Ref, Note: e.Note})
	}
	ctx, cancel := callCtx(ctx)
	defer cancel()
	res, err := h.cl.Proposals.CreateProposal(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, nil, proposalsOff(err)
	}
	return result(res.Msg)
}

func (h *handlers) listProposals(ctx context.Context, _ *mcp.CallToolRequest, in listProposalsInput) (*mcp.CallToolResult, any, error) {
	state := strings.TrimSpace(in.State)
	switch state {
	case "":
		state = "open"
	case "all":
		state = ""
	default:
		if err := oneOf("state", state, "open", "proposed", "approved", "applying", "applied", "failed", "rejected", "withdrawn", "expired"); err != nil {
			return nil, nil, err
		}
	}
	if in.Kind != "" {
		if err := oneOf("kind", in.Kind, proposalKinds...); err != nil {
			return nil, nil, err
		}
	}
	if err := validText("cluster_id", in.ClusterID, 253); err != nil {
		return nil, nil, err
	}
	req := &kuberov1.ListProposalsRequest{
		ClusterId: in.ClusterID, State: state, Kind: in.Kind, Limit: int32(clamp(in.Limit, 20, 1, 50)),
	}
	if in.Mine {
		req.CreatedBy = "me"
	}
	ctx, cancel := callCtx(ctx)
	defer cancel()
	res, err := h.cl.Proposals.ListProposals(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, nil, proposalsOff(err)
	}
	return result(res.Msg)
}

func validProposalID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("id is required")
	}
	return id, validText("id", id, 64)
}

func (h *handlers) getProposal(ctx context.Context, _ *mcp.CallToolRequest, in proposalIDInput) (*mcp.CallToolResult, any, error) {
	id, err := validProposalID(in.ID)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := callCtx(ctx)
	defer cancel()
	res, err := h.cl.Proposals.GetProposal(ctx, connect.NewRequest(&kuberov1.GetProposalRequest{Id: id}))
	if err != nil {
		return nil, nil, proposalsOff(err)
	}
	return result(res.Msg)
}

func (h *handlers) withdrawProposal(ctx context.Context, _ *mcp.CallToolRequest, in proposalIDInput) (*mcp.CallToolResult, any, error) {
	id, err := validProposalID(in.ID)
	if err != nil {
		return nil, nil, err
	}
	if err := validText("reason", in.Reason, 2000); err != nil {
		return nil, nil, err
	}
	ctx, cancel := callCtx(ctx)
	defer cancel()
	res, err := h.cl.Proposals.WithdrawProposal(ctx, connect.NewRequest(&kuberov1.WithdrawProposalRequest{Id: id, Reason: in.Reason}))
	if err != nil {
		return nil, nil, proposalsOff(err)
	}
	return result(res.Msg)
}
