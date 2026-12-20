// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// Package actions is the operator's side of the control-plane action
// channel. On a timer the operator calls out (the control plane never
// calls in, and never holds cluster credentials) and:
//
//   - reports the policies it sees, so the dashboard and CLI show them;
//   - applies arm / disarm requests an admin made there, by setting the
//     same annotation `kubectl annotate` would;
//   - turns each approved proposal into a short-lived RightsizingPolicy
//     scoped to one workload, lets the ordinary reconciler and all of
//     its guards do the work, and reports what happened.
//
// Nothing here patches a workload. The only writer is the
// RightsizingPolicy reconciler.
package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
	kubeherov1 "github.com/kubehero-io/platform/services/operator/api/v1"
	"github.com/kubehero-io/platform/services/operator/internal/controller"
)

// LabelProposal marks the short-lived policy created for a proposal.
const LabelProposal = controller.LabelProposal

const (
	AnnotationProposalID  = "kubehero.kubehero.io/proposal-id"
	AnnotationApprovedBy  = "kubehero.kubehero.io/approved-by"
	AnnotationApprovedVia = "kubehero.kubehero.io/approved-via"
	AnnotationArmedBy     = "kubehero.kubehero.io/armed-by"

	policyPrefix = "kh-proposal-"

	defaultInterval = 30 * time.Second
	// evaluateGrace is how long a proposal policy may sit unevaluated,
	// or without live data, before the proposal is failed.
	evaluateGrace = 5 * time.Minute
	callTimeout   = 15 * time.Second
	maxMessage    = 1500
)

// DefaultProtected mirrors the control plane's list. The operator
// checks again: an approved action naming one of these is refused here
// even if the control plane let it through.
var DefaultProtected = []string{"kube-system", "kube-public", "kube-node-lease", "kubehero-system"}

// API is the slice of ActionService the syncer uses.
type API interface {
	SyncCluster(context.Context, *connect.Request[kuberov1.SyncClusterRequest]) (*connect.Response[kuberov1.SyncClusterResponse], error)
	ReportAction(context.Context, *connect.Request[kuberov1.ReportActionRequest]) (*connect.Response[kuberov1.ReportActionResponse], error)
}

// Syncer runs the pull loop. It is a controller-runtime Runnable.
type Syncer struct {
	Client client.Client
	API    API
	// ClusterID is this cluster's id (CLUSTER_ID).
	ClusterID string
	// Namespace is where proposal policies are created: the operator's own.
	Namespace string
	// Protected namespaces are never a target; the operator's namespace
	// is always added.
	Protected []string
	Interval  time.Duration
	Version   string
	Now       func() time.Time
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// NeedLeaderElection keeps the loop on one replica.
func (s *Syncer) NeedLeaderElection() bool { return true }

// Start blocks until ctx is done.
func (s *Syncer) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("actions")
	interval := s.Interval
	if interval <= 0 {
		interval = defaultInterval
	}
	log.Info("Action channel started", "cluster", s.ClusterID, "namespace", s.Namespace, "interval", interval.String())
	failures := 0
	for {
		next, err := s.Tick(ctx)
		if err != nil {
			failures++
			// One line per failure streak start, then every tenth: a
			// control plane that is down must not flood the log.
			if failures == 1 || failures%10 == 0 {
				log.Error(err, "Action channel sync failed", "consecutiveFailures", failures)
			}
		} else {
			if failures > 0 {
				log.Info("Action channel recovered", "afterFailures", failures)
			}
			failures = 0
			if next > 0 {
				interval = next
			}
		}
		wait := interval
		if failures > 0 {
			wait = backoff(interval, failures)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func backoff(base time.Duration, failures int) time.Duration {
	d := base
	for i := 1; i < failures && d < 5*time.Minute; i++ {
		d *= 2
	}
	if d > 5*time.Minute {
		d = 5 * time.Minute
	}
	return d
}

// Tick is one round trip. It returns the poll interval the control
// plane asked for (0 = keep the current one).
func (s *Syncer) Tick(ctx context.Context) (time.Duration, error) {
	log := logf.FromContext(ctx).WithName("actions")
	observed, proposalPolicies, err := s.observe(ctx)
	if err != nil {
		return 0, err
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	resp, err := s.API.SyncCluster(callCtx, connect.NewRequest(&kuberov1.SyncClusterRequest{
		ClusterId: s.ClusterID, Policies: observed, OperatorVersion: s.Version,
	}))
	cancel()
	if err != nil {
		// Fail closed: with no word from the control plane nothing new
		// starts. Policies already created keep their own guards.
		return 0, fmt.Errorf("SyncCluster: %w", err)
	}

	for _, in := range resp.Msg.GetArmIntents() {
		if err := s.applyArmIntent(ctx, in); err != nil {
			log.Error(err, "Failed to apply arm request", "kind", in.GetKind(), "policy", in.GetNamespace()+"/"+in.GetName())
		}
	}

	wanted := map[string]bool{}
	for _, a := range resp.Msg.GetActions() {
		wanted[a.GetProposalId()] = true
		if err := s.handle(ctx, a, proposalPolicies[a.GetProposalId()]); err != nil {
			log.Error(err, "Failed to handle approved proposal", "proposal", a.GetProposalId())
		}
	}
	// A proposal policy the control plane no longer lists (withdrawn,
	// timed out, or the feature was switched off) is removed.
	for id, rp := range proposalPolicies {
		if wanted[id] {
			continue
		}
		if err := s.Client.Delete(ctx, rp); err != nil && !apierrors.IsNotFound(err) {
			log.Error(err, "Failed to remove a stale proposal policy", "policy", rp.Name)
		} else {
			log.Info("Removed proposal policy that is no longer approved", "policy", rp.Name, "proposal", id)
		}
	}

	poll := time.Duration(resp.Msg.GetPollSeconds()) * time.Second
	if poll < 10*time.Second || poll > 5*time.Minute {
		poll = 0
	}
	return poll, nil
}

// observe lists every policy in the cluster. Proposal policies are
// returned separately, keyed by proposal id, and are not reported.
func (s *Syncer) observe(ctx context.Context) ([]*kuberov1.ObservedPolicy, map[string]*kubeherov1.RightsizingPolicy, error) {
	var out []*kuberov1.ObservedPolicy
	add := func(kind string, obj client.Object, spec any) {
		b, err := json.Marshal(spec)
		if err != nil {
			b = []byte("{}")
		}
		out = append(out, &kuberov1.ObservedPolicy{
			Kind: kind, Namespace: obj.GetNamespace(), Name: obj.GetName(), SpecJson: string(b),
			Generation: obj.GetGeneration(), Armed: obj.GetAnnotations()[controller.AnnotationArmed] == "true",
		})
	}
	var budgets kubeherov1.BudgetPolicyList
	if err := s.Client.List(ctx, &budgets); err != nil {
		return nil, nil, fmt.Errorf("list BudgetPolicies: %w", err)
	}
	for i := range budgets.Items {
		add("BudgetPolicy", &budgets.Items[i], budgets.Items[i].Spec)
	}
	var ceilings kubeherov1.CeilingPolicyList
	if err := s.Client.List(ctx, &ceilings); err != nil {
		return nil, nil, fmt.Errorf("list CeilingPolicies: %w", err)
	}
	for i := range ceilings.Items {
		add("CeilingPolicy", &ceilings.Items[i], ceilings.Items[i].Spec)
	}
	var rights kubeherov1.RightsizingPolicyList
	if err := s.Client.List(ctx, &rights); err != nil {
		return nil, nil, fmt.Errorf("list RightsizingPolicies: %w", err)
	}
	proposals := map[string]*kubeherov1.RightsizingPolicy{}
	for i := range rights.Items {
		rp := &rights.Items[i]
		if id := rp.Labels[LabelProposal]; id != "" {
			if rp.Namespace == s.Namespace {
				proposals[id] = rp
			}
			continue
		}
		add("RightsizingPolicy", rp, rp.Spec)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	return out, proposals, nil
}

// applyArmIntent sets or clears the arming annotation an admin asked
// for in the dashboard or CLI.
func (s *Syncer) applyArmIntent(ctx context.Context, in *kuberov1.ArmIntent) error {
	var obj client.Object
	switch in.GetKind() {
	case "BudgetPolicy":
		obj = &kubeherov1.BudgetPolicy{}
	case "CeilingPolicy":
		obj = &kubeherov1.CeilingPolicy{}
	case "RightsizingPolicy":
		obj = &kubeherov1.RightsizingPolicy{}
	default:
		return fmt.Errorf("unknown policy kind %q", in.GetKind())
	}
	key := client.ObjectKey{Namespace: in.GetNamespace(), Name: in.GetName()}
	if err := s.Client.Get(ctx, key, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil // gone; the next sync drops it from the mirror
		}
		return err
	}
	if obj.GetLabels()[LabelProposal] != "" {
		return nil // proposal policies are armed by approval only
	}
	armed := obj.GetAnnotations()[controller.AnnotationArmed] == "true"
	if armed == in.GetArmed() {
		return nil
	}
	base := obj.DeepCopyObject().(client.Object)
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	if in.GetArmed() {
		ann[controller.AnnotationArmed] = "true"
	} else {
		ann[controller.AnnotationArmed] = "false"
	}
	if by := clip(in.GetActor(), 200); by != "" {
		ann[AnnotationArmedBy] = by
	}
	obj.SetAnnotations(ann)
	if err := s.Client.Patch(ctx, obj, client.MergeFrom(base)); err != nil {
		return err
	}
	logf.FromContext(ctx).WithName("actions").Info("Applied arm request",
		"kind", in.GetKind(), "policy", key.String(), "armed", in.GetArmed(), "by", in.GetActor())
	return nil
}

var dns1123 = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{6,62}[a-z0-9]$`)

func (s *Syncer) protected(ns string) bool {
	if ns == s.Namespace {
		return true
	}
	list := s.Protected
	if len(list) == 0 {
		list = DefaultProtected
	}
	for _, p := range list {
		// A malformed pattern protects everything: a typo in the list
		// must not silently leave a namespace open.
		if ok, err := path.Match(p, ns); ok || err != nil || p == ns {
			return true
		}
	}
	return false
}

func policyName(id string) string { return policyPrefix + id }

// handle moves one approved proposal forward.
func (s *Syncer) handle(ctx context.Context, a *kuberov1.ClusterAction, existing *kubeherov1.RightsizingPolicy) error {
	id := a.GetProposalId()
	// Refuse anything that is not exactly what this operator knows how
	// to do. Each refusal is reported so the proposal does not hang.
	switch {
	case !idRE.MatchString(id):
		return fmt.Errorf("proposal id %q is not usable as a resource name", id)
	case a.GetKind() != "rightsizing.apply":
		return s.finish(ctx, id, existing, "failed", fmt.Sprintf("this operator does not apply %q", a.GetKind()), nil)
	case a.GetWorkloadKind() != "Deployment" && a.GetWorkloadKind() != "StatefulSet":
		return s.finish(ctx, id, existing, "failed", fmt.Sprintf("workload kind %q is not supported", a.GetWorkloadKind()), nil)
	case !dns1123.MatchString(a.GetNamespace()) || !dns1123.MatchString(a.GetWorkload()):
		return s.finish(ctx, id, existing, "failed", "namespace or workload name is not valid", nil)
	case s.protected(a.GetNamespace()):
		return s.finish(ctx, id, existing, "failed", fmt.Sprintf("namespace %q is protected on this cluster", a.GetNamespace()), nil)
	}

	if existing == nil {
		if a.GetState() == "applying" {
			// We created the policy on an earlier pass and it is gone:
			// someone removed it. Do not quietly start over.
			return s.finish(ctx, id, nil, "failed", "the proposal's policy was removed from the cluster before it finished", nil)
		}
		rp := s.policyFor(a)
		// Dry run first: the API server returns the object as it would
		// store it. An installed CRD older than this operator drops the
		// fields that confine the policy to one workload, and such a
		// policy must never be created.
		probe := rp.DeepCopy()
		if err := s.Client.Create(ctx, probe, client.DryRunAll); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("dry-run policy %s: %w", rp.Name, err)
		} else if err == nil && !s.matches(probe, a) {
			return s.finish(ctx, id, nil, "failed",
				"the RightsizingPolicy CRD installed in this cluster is older than the operator and cannot confine a change to one workload; "+
					"apply the chart's crds/ directory and approve a new proposal", nil)
		}
		if err := s.Client.Create(ctx, rp); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create policy %s: %w", rp.Name, err)
		}
		logf.FromContext(ctx).WithName("actions").Info("Created policy for approved proposal",
			"policy", rp.Name, "proposal", id, "target", a.GetNamespace()+"/"+a.GetWorkloadKind()+"/"+a.GetWorkload(),
			"approvedBy", a.GetApprovedBy())
		return s.report(ctx, id, "applying", "policy "+rp.Name+" created; waiting for the operator's guards", nil)
	}

	// The policy must be the one this operator would have written.
	if !s.matches(existing, a) {
		return s.finish(ctx, id, existing, "failed", "a policy with this proposal's name exists but does not match the approved target", nil)
	}
	state, msg, ids, done := s.outcome(existing, a)
	if !done {
		if a.GetState() != "applying" {
			return s.report(ctx, id, "applying", "policy "+existing.Name+" created; waiting for the operator's guards", nil)
		}
		return nil
	}
	return s.finish(ctx, id, existing, state, msg, ids)
}

func (s *Syncer) policyFor(a *kuberov1.ClusterAction) *kubeherov1.RightsizingPolicy {
	return &kubeherov1.RightsizingPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      policyName(a.GetProposalId()),
			Namespace: s.Namespace,
			Labels:    map[string]string{LabelProposal: a.GetProposalId()},
			Annotations: map[string]string{
				// Approval is the arming step for this one change.
				controller.AnnotationArmed: "true",
				AnnotationProposalID:       a.GetProposalId(),
				AnnotationApprovedBy:       clip(a.GetApprovedBy(), 200),
				AnnotationApprovedVia:      clip(a.GetApprovedVia(), 60),
			},
		},
		Spec: kubeherov1.RightsizingPolicySpec{
			Scope: kubeherov1.Scope{NamespaceSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"kubernetes.io/metadata.name": a.GetNamespace()},
			}},
			Targets:        []string{a.GetWorkloadKind() + "/" + a.GetWorkload()},
			Mode:           kubeherov1.RightsizingModeApply,
			ReductionsOnly: true,
		},
	}
}

func (s *Syncer) matches(rp *kubeherov1.RightsizingPolicy, a *kuberov1.ClusterAction) bool {
	want := s.policyFor(a)
	sel := rp.Spec.Scope.NamespaceSelector
	return rp.Name == want.Name &&
		rp.Spec.Mode == kubeherov1.RightsizingModeApply && rp.Spec.ReductionsOnly &&
		len(rp.Spec.Targets) == 1 && rp.Spec.Targets[0] == want.Spec.Targets[0] &&
		rp.Spec.Scope.ClusterSelector == nil && sel != nil && len(sel.MatchExpressions) == 0 &&
		len(sel.MatchLabels) == 1 && sel.MatchLabels["kubernetes.io/metadata.name"] == a.GetNamespace() &&
		!rp.Spec.AdjustLimits && len(rp.Spec.Exclude) == 0
}

// outcome reads the reconciler's verdict from the policy status.
func (s *Syncer) outcome(rp *kubeherov1.RightsizingPolicy, a *kuberov1.ClusterAction) (state, msg string, changeIDs []string, done bool) {
	age := s.now().Sub(rp.CreationTimestamp.Time)
	evaluated := rp.Status.ObservedGeneration == rp.Generation && rp.Status.LastEvaluated != nil
	if !evaluated {
		if ready := meta.FindStatusCondition(rp.Status.Conditions, controller.ConditionReady); ready != nil &&
			ready.Status == metav1.ConditionFalse && rp.Status.ObservedGeneration == rp.Generation {
			return "failed", "the operator rejected the policy: " + ready.Message, nil, true
		}
		if age > evaluateGrace {
			return "failed", "the operator did not evaluate the policy in time", nil, true
		}
		return "", "", nil, false
	}

	var applied, refused []string
	seen := map[string]bool{}
	for _, c := range rp.Status.PlannedChanges {
		if c.Namespace != a.GetNamespace() || c.Workload != a.GetWorkload() || c.Kind != a.GetWorkloadKind() {
			continue
		}
		switch c.Outcome {
		case kubeherov1.ChangeOutcomeApplied:
			applied = append(applied, describe(c))
			if c.ChangeID != "" && !seen[c.ChangeID] {
				seen[c.ChangeID] = true
				changeIDs = append(changeIDs, c.ChangeID)
			}
		default:
			refused = append(refused, c.Container+": "+orText(c.Reason, c.Outcome))
		}
	}
	if len(applied) > 0 {
		msg = strings.Join(applied, "; ")
		if len(refused) > 0 {
			msg += " · left alone: " + strings.Join(refused, "; ")
		}
		if len(changeIDs) > 0 {
			msg += " · undo: kubehero undo " + changeIDs[0]
		}
		return "applied", clip(msg, maxMessage), changeIDs, true
	}
	if len(refused) > 0 {
		return "failed", clip("a safety guard refused the change: "+strings.Join(refused, "; "), maxMessage), nil, true
	}

	// Evaluated, nothing planned for the target.
	data := meta.FindStatusCondition(rp.Status.Conditions, controller.ConditionDataAvailable)
	if data != nil && data.Status == metav1.ConditionFalse {
		if age <= evaluateGrace {
			return "", "", nil, false // the control plane may just be restarting
		}
		return "failed", "no live recommendation data: " + data.Message, nil, true
	}
	if rp.Status.WorkloadsInScope == 0 {
		return "failed", fmt.Sprintf("%s %s/%s was not found, or it opted out of rightsizing",
			a.GetWorkloadKind(), a.GetNamespace(), a.GetWorkload()), nil, true
	}
	return "failed", "nothing to change right now: no recommendation for this workload passed the confidence and observation-window checks", nil, true
}

func describe(c kubeherov1.PlannedChange) string {
	var bits []string
	if c.CPURequest != nil {
		bits = append(bits, "cpu "+c.CPURequest.From.String()+" to "+c.CPURequest.To.String())
	}
	if c.MemoryRequest != nil {
		bits = append(bits, "memory "+c.MemoryRequest.From.String()+" to "+c.MemoryRequest.To.String())
	}
	out := c.Container + ": " + strings.Join(bits, ", ")
	if c.Reason != "" {
		out += " (" + c.Reason + ")"
	}
	return out
}

func orText(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n]
	}
	return s
}

// finish reports a terminal state and then removes the policy. The
// report goes first: if it fails, the policy stays and the next pass
// retries, so an outcome is never lost.
func (s *Syncer) finish(ctx context.Context, id string, rp *kubeherov1.RightsizingPolicy, state, msg string, changeIDs []string) error {
	if err := s.report(ctx, id, state, msg, changeIDs); err != nil {
		return err
	}
	if rp != nil {
		if err := s.Client.Delete(ctx, rp); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete policy %s: %w", rp.Name, err)
		}
	}
	logf.FromContext(ctx).WithName("actions").Info("Proposal finished", "proposal", id, "state", state, "message", msg)
	return nil
}

func (s *Syncer) report(ctx context.Context, id, state, msg string, changeIDs []string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	_, err := s.API.ReportAction(ctx, connect.NewRequest(&kuberov1.ReportActionRequest{
		ClusterId: s.ClusterID, ProposalId: id, State: state, Message: clip(msg, maxMessage), ChangeIds: changeIDs,
	}))
	if err != nil {
		return fmt.Errorf("ReportAction(%s, %s): %w", id, state, err)
	}
	return nil
}
