// SPDX-License-Identifier: Apache-2.0
// Copyright (c) KubeHero contributors

package cmd

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	khfmt "github.com/kubehero-io/platform/cli/kubehero/internal/fmt"
	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
)

// proposals is the human side of agent actions: see what agents (and
// people) have asked for, and decide. Approving is admin-only on the
// server; an agent token cannot do it.
func proposalsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "proposals",
		Aliases: []string{"proposal"},
		Short:   "Review changes that agents and people have proposed",
		Long: `Agents never change a cluster. They file a proposal; an admin approves or
rejects it; the cluster's operator applies an approved one through its
usual safety guards, and every change can be undone.

A rightsizing proposal names a workload and nothing else: the sizes are
KubeHero's own measured recommendation, re-read when you approve.`,
		Example: `  kubehero proposals list
  kubehero proposals show 7c1f0a52
  kubehero proposals approve 7c1f0a52 --reason "matches last week's review"
  kubehero proposals reject 7c1f0a52 --reason "freeze until the 3rd"
  kubehero proposals create --kind rightsizing.apply --cluster prod-eu \
      --target shop/Deployment/cart --rationale "requests are 4x the measured p95"`,
	}
	c.AddCommand(proposalsListCmd(), proposalsShowCmd(), proposalsDecideCmd("approve"), proposalsDecideCmd("reject"),
		proposalsDecideCmd("withdraw"), proposalsCreateCmd())
	return c
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func since(ts string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "in " + until(-d)
	case d < time.Minute:
		return "just now"
	}
	return until(d) + " ago"
}

func until(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func proposalsListCmd() *cobra.Command {
	var state, cluster, kind string
	var mine bool
	var limit int
	c := &cobra.Command{
		Use:   "list",
		Short: "List proposals (open ones by default)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, cfg, err := signalClients()
			if err != nil {
				return err
			}
			req := &kuberov1.ListProposalsRequest{ClusterId: cluster, Kind: kind, Limit: int32(limit)}
			if state != "all" {
				req.State = state
			}
			if mine {
				req.CreatedBy = "me"
			}
			ctx, cancel := unaryCtx(cmd)
			defer cancel()
			res, err := cl.Proposals.ListProposals(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			now := time.Now()
			rows := make([]*khfmt.Row, 0, len(res.Msg.GetProposals()))
			for _, p := range res.Msg.GetProposals() {
				saves := ""
				if p.GetExpectedMonthlyUsd() > 0 {
					saves = usd(p.GetExpectedMonthlyUsd())
				}
				rows = append(rows, khfmt.NewRow().
					Set("id", shortID(p.GetId())).
					Set("state", p.GetState()).
					Set("change", p.GetKind()+" "+p.GetTarget()).
					Set("$/mo", saves).
					Set("by", p.GetCreatedBy()+" ("+p.GetCreatedByRole()+")").
					Set("filed", since(p.GetCreatedAt(), now)).
					Set("cluster", p.GetClusterId()).
					Set("risk", p.GetRisk()).
					Set("summary", p.GetSummary()))
			}
			if err := render(cmd, cfg, rows, res.Msg); err != nil {
				return err
			}
			if !structuredOutput(cfg) {
				out := cmd.OutOrStdout()
				if !res.Msg.GetEnabled() {
					fmt.Fprintln(out, "\nAgent actions are switched off on this control plane (Helm: agents.enabled=true).")
				} else if len(rows) == 0 {
					fmt.Fprintln(out, "No proposals.")
				}
			}
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&state, "state", "open", "open | proposed | approved | applying | applied | failed | rejected | withdrawn | expired | all")
	f.StringVar(&cluster, "cluster", "", "Cluster id")
	f.StringVar(&kind, "kind", "", "rightsizing.apply | alert_rule.upsert | silence.create")
	f.BoolVar(&mine, "mine", false, "Only proposals filed with this token")
	f.IntVar(&limit, "limit", 50, "Max rows")
	return c
}

// resolveProposal accepts a full id or a unique prefix of an id.
func resolveProposal(cmd *cobra.Command, cl proposalLister, ref string) (*kuberov1.Proposal, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("a proposal id is required")
	}
	ctx, cancel := unaryCtx(cmd)
	defer cancel()
	if len(ref) >= 32 {
		res, err := cl.GetProposal(ctx, connect.NewRequest(&kuberov1.GetProposalRequest{Id: ref}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetProposal(), nil
	}
	res, err := cl.ListProposals(ctx, connect.NewRequest(&kuberov1.ListProposalsRequest{Limit: 500}))
	if err != nil {
		return nil, err
	}
	var found []*kuberov1.Proposal
	for _, p := range res.Msg.GetProposals() {
		if strings.HasPrefix(p.GetId(), ref) {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no proposal starts with %q", ref)
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%q matches %d proposals; give more of the id", ref, len(found))
}

type proposalLister interface {
	GetProposal(ctxT, *connect.Request[kuberov1.GetProposalRequest]) (*connect.Response[kuberov1.GetProposalResponse], error)
	ListProposals(ctxT, *connect.Request[kuberov1.ListProposalsRequest]) (*connect.Response[kuberov1.ListProposalsResponse], error)
}

func printProposal(out io.Writer, p *kuberov1.Proposal, now time.Time) {
	line := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			fmt.Fprintf(out, "%-10s %s\n", k, v)
		}
	}
	line("Proposal", p.GetId())
	line("State", p.GetState())
	line("Change", p.GetKind()+" "+p.GetTarget())
	line("Cluster", p.GetClusterId())
	line("Summary", p.GetSummary())
	if p.GetExpectedMonthlyUsd() > 0 {
		line("Saves", usd(p.GetExpectedMonthlyUsd())+"/mo (estimate)")
	}
	line("Risk", p.GetRisk())
	line("Filed by", fmt.Sprintf("%s (%s), %s", p.GetCreatedBy(), p.GetCreatedByRole(), since(p.GetCreatedAt(), now)))
	if p.GetState() == "proposed" {
		line("Expires", since(p.GetExpiresAt(), now))
	}
	line("Why", p.GetRationale())
	if len(p.GetChanges()) > 0 {
		fmt.Fprintln(out, "\nMeasured change (KubeHero's numbers, not the proposer's):")
		for _, c := range p.GetChanges() {
			fmt.Fprintf(out, "  %-16s cpu %s → %s · memory %s → %s · %s/mo · confidence %s\n", c.GetContainer(),
				cores(c.GetCpuRequestFromCores()), cores(c.GetCpuRequestToCores()),
				bytesIEC(float64(c.GetMemRequestFromBytes())), bytesIEC(float64(c.GetMemRequestToBytes())),
				usd(c.GetSavingsUsdMonth()), c.GetConfidence())
		}
		fmt.Fprintln(out, "  The operator re-checks every guard and moves at most 50% per change.")
	}
	if p.GetKind() != "rightsizing.apply" && strings.TrimSpace(p.GetParamsJson()) != "" && p.GetParamsJson() != "{}" {
		fmt.Fprintf(out, "\nParams: %s\n", p.GetParamsJson())
	}
	if len(p.GetEvidence()) > 0 {
		fmt.Fprintln(out, "\nEvidence:")
		for _, e := range p.GetEvidence() {
			fmt.Fprintf(out, "  [%s] %s %s\n", e.GetType(), e.GetRef(), e.GetNote())
		}
	}
	if p.GetDecidedBy() != "" {
		fmt.Fprintln(out)
		line("Decided", fmt.Sprintf("%s by %s (%s), %s", p.GetState(), p.GetDecidedBy(), p.GetDecidedVia(), since(p.GetDecidedAt(), now)))
		line("Reason", p.GetDecisionReason())
	}
	line("Result", p.GetResult())
	for _, id := range p.GetChangeIds() {
		line("Undo", "kubehero undo "+id)
	}
}

func proposalsShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show one proposal: the measured change, the evidence, the decision",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, cfg, err := signalClients()
			if err != nil {
				return err
			}
			p, err := resolveProposal(cmd, cl.Proposals, args[0])
			if err != nil {
				return err
			}
			if structuredOutput(cfg) {
				return render(cmd, cfg, nil, p)
			}
			printProposal(cmd.OutOrStdout(), p, time.Now())
			return nil
		},
	}
}

func proposalsDecideCmd(verb string) *cobra.Command {
	var reason string
	short := map[string]string{
		"approve":  "Approve a proposal (admin). The operator then applies it",
		"reject":   "Reject a proposal (admin)",
		"withdraw": "Withdraw a proposal you filed, before it is applied",
	}[verb]
	c := &cobra.Command{
		Use:   verb + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, cfg, err := signalClients()
			if err != nil {
				return err
			}
			p, err := resolveProposal(cmd, cl.Proposals, args[0])
			if err != nil {
				return err
			}
			ctx, cancel := unaryCtx(cmd)
			defer cancel()
			var got *kuberov1.Proposal
			switch verb {
			case "approve":
				res, err := cl.Proposals.ApproveProposal(ctx, connect.NewRequest(&kuberov1.ApproveProposalRequest{Id: p.GetId(), Reason: reason}))
				if err != nil {
					return err
				}
				got = res.Msg.GetProposal()
			case "reject":
				res, err := cl.Proposals.RejectProposal(ctx, connect.NewRequest(&kuberov1.RejectProposalRequest{Id: p.GetId(), Reason: reason}))
				if err != nil {
					return err
				}
				got = res.Msg.GetProposal()
			default:
				res, err := cl.Proposals.WithdrawProposal(ctx, connect.NewRequest(&kuberov1.WithdrawProposalRequest{Id: p.GetId(), Reason: reason}))
				if err != nil {
					return err
				}
				got = res.Msg.GetProposal()
			}
			if structuredOutput(cfg) {
				return render(cmd, cfg, nil, got)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "%s %s: %s\n", shortID(got.GetId()), got.GetState(), got.GetSummary())
			switch got.GetState() {
			case "approved":
				fmt.Fprintf(out, "The operator in %s picks it up within about 30 seconds. Follow it with: kubehero proposals show %s\n",
					got.GetClusterId(), shortID(got.GetId()))
			case "applied", "failed":
				fmt.Fprintln(out, got.GetResult())
			}
			return nil
		},
	}
	c.Flags().StringVar(&reason, "reason", "", "Why (recorded in the audit log)")
	return c
}

func proposalsCreateCmd() *cobra.Command {
	var kind, cluster, target, params, rationale string
	var evidence []string
	c := &cobra.Command{
		Use:   "create",
		Short: "File a proposal yourself (what an agent does through MCP)",
		Example: `  kubehero proposals create --kind rightsizing.apply --cluster prod-eu \
      --target shop/Deployment/cart --rationale "requests are 4x the measured p95"
  kubehero proposals create --kind silence.create --target HighErrorRate \
      --params '{"duration":"2h","comment":"planned rollout"}' --rationale "rollout window"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(kind) == "" || strings.TrimSpace(target) == "" || strings.TrimSpace(rationale) == "" {
				return errors.New("--kind, --target and --rationale are required")
			}
			req := &kuberov1.CreateProposalRequest{ClusterId: cluster, Kind: kind, Target: target, ParamsJson: params, Rationale: rationale}
			for _, e := range evidence {
				typ, ref, ok := strings.Cut(e, "=")
				if !ok {
					return fmt.Errorf("--evidence %q: want type=reference, e.g. note=\"p95 is 300m\"", e)
				}
				req.Evidence = append(req.Evidence, &kuberov1.ProposalEvidence{Type: strings.TrimSpace(typ), Ref: ref})
			}
			cl, cfg, err := signalClients()
			if err != nil {
				return err
			}
			ctx, cancel := unaryCtx(cmd)
			defer cancel()
			res, err := cl.Proposals.CreateProposal(ctx, connect.NewRequest(req))
			if err != nil {
				return err
			}
			if structuredOutput(cfg) {
				return render(cmd, cfg, nil, res.Msg)
			}
			out := cmd.OutOrStdout()
			if res.Msg.GetExisting() {
				fmt.Fprintln(out, "An open proposal for this change already exists:")
			}
			printProposal(out, res.Msg.GetProposal(), time.Now())
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&kind, "kind", "", "rightsizing.apply | alert_rule.upsert | silence.create")
	f.StringVar(&cluster, "cluster", "", "Cluster id (required for rightsizing.apply)")
	f.StringVar(&target, "target", "", "<namespace>/<Deployment|StatefulSet>/<name>, a rule name or an alert name")
	f.StringVar(&params, "params", "", "JSON params (not used by rightsizing.apply)")
	f.StringVar(&rationale, "rationale", "", "Why this change should be made")
	f.StringArrayVar(&evidence, "evidence", nil, "type=reference, repeatable (types: recommendation, alert, logql, anomaly, note)")
	return c
}
